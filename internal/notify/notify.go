// Package notify: notifikasi in-app (UM-09/PS-17) + daftar jenis & pengaturan (UM-13).
// Push/WA lewat message_outbox dikirim worker (fase 2); di sini baris notifications saja.
package notify

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/db"
)

// Type: jenis notifikasi §11. Locked = tidak bisa dimatikan (keamanan, persetujuan, pembayaran).
type Type struct {
	Key, Label string
	Locked     bool
}

var StaffTypes = []Type{
	{"session.created", "Jadwal baru", false},
	{"session.changed", "Jadwal berubah", false},
	{"session.cancelled", "Jadwal dibatalkan", false},
	{"session.patient_arrived", "Pasien sudah datang", false},
	{"booking.new", "Booking baru", false},
	{"session.ready_to_bill", "Sesi siap ditagih", false},
	{"payment.paid", "Pembayaran berhasil", true},
	{"payment.failed", "Pembayaran gagal", true},
	{"cash.handover_pending", "Setoran kas tertunda", false},
	{"approval.new", "Permintaan persetujuan", true},
	{"approval.decided", "Persetujuan diputuskan", true},
	{"commission.approved", "Komisi disetujui", false},
	{"leave.decided", "Keputusan cuti", true},
	{"cash.difference", "Selisih kas", true},
	{"exercise.note_from_patient", "Catatan latihan dari pasien", false},
	{"announcement", "Pengumuman", false},
}

// PatientTypes: notifikasi lonceng aplikasi pasien. Pembayaran terkunci (selalu dikirim).
var PatientTypes = []Type{
	{"booking.accepted", "Booking dikonfirmasi", false},
	{"booking.proposed", "Klinik mengusulkan jam lain", false},
	{"booking.rejected", "Booking tidak dapat diterima", false},
	{"session.reminder", "Pengingat jadwal", false},
	{"session.arrived", "Terapis home visit tiba", false},
	{"session.summary", "Ringkasan sesi", false},
	{"exercise.program", "Program latihan baru", false},
	{"payment.paid", "Pembayaran berhasil", true},
	{"payment.failed", "Pembayaran gagal", true},
	{"payment.expired", "Pembayaran kedaluwarsa", true},
	{"package.activated", "Paket aktif", true},
}

type Message struct {
	Type, Title, Body string
	DeepLink          string
	Data              map[string]any
}

// Staff membuat notifikasi in-app untuk sejumlah staf (dalam transaksi pemanggil).
func Staff(ctx context.Context, q *db.Queries, ids []uuid.UUID, m Message) error {
	return send(ctx, q, db.SubjectTypeStaff, ids, m)
}

func Patient(ctx context.Context, q *db.Queries, ids []uuid.UUID, m Message) error {
	return send(ctx, q, db.SubjectTypePatient, ids, m)
}

// ToPatient: kirim ke akun aplikasi milik pasien (tanpa akun → dilewati, bukan error).
func ToPatient(ctx context.Context, q *db.Queries, patientID uuid.UUID, m Message) error {
	ids, err := q.PatientAccountIDs(ctx, patientID)
	if err != nil || len(ids) == 0 {
		return err
	}
	return Patient(ctx, q, ids, m)
}

// ToSessionPatient: seperti [ToPatient], pasien dicari dari sesi.
func ToSessionPatient(ctx context.Context, q *db.Queries, sessionID uuid.UUID, m Message) error {
	ids, err := q.PatientAccountIDsBySession(ctx, sessionID)
	if err != nil || len(ids) == 0 {
		return err
	}
	return Patient(ctx, q, ids, m)
}

func send(ctx context.Context, q *db.Queries, kind db.SubjectType, ids []uuid.UUID, m Message) error {
	data := m.Data
	if data == nil {
		data = map[string]any{}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var link *string
	if m.DeepLink != "" {
		link = &m.DeepLink
	}
	// Semua penerima diproses sekaligus: (1) satu batch berisi notifikasi + token, preferensi & jam tenang tiap
	// penerima, (2) satu batch antrean push. Dulu 2–5 query per penerima berurutan (±83 ms per query ke DB).
	// Push lewat message_outbox (§11): jenis terkunci (keamanan, persetujuan, pembayaran) selalu dikirim; selain itu hormati pengaturan & jam tenang.
	type rcpt struct {
		id                uuid.UUID
		createErr, tokErr error
		prefErr, quietErr error
		tokens            []*string
		on                bool
		qh                db.QuietHour
	}
	locked := TypeLocked(m.Type)
	seen := map[uuid.UUID]bool{}
	var rs []*rcpt
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			rs = append(rs, &rcpt{id: id})
		}
	}
	var calls []db.Call
	for _, r := range rs {
		calls = append(calls,
			func(q *db.Queries) {
				r.createErr = q.CreateNotification(ctx, db.CreateNotificationParams{RecipientType: kind, RecipientID: r.id, Type: m.Type,
					Title: m.Title, Body: m.Body, DeepLink: link, Data: raw})
			},
			func(q *db.Queries) {
				r.tokens, r.tokErr = q.PushTokensOf(ctx, db.PushTokensOfParams{SubjectType: kind, SubjectID: r.id})
			})
		if !locked {
			calls = append(calls,
				func(q *db.Queries) {
					r.on, r.prefErr = q.PrefEnabled(ctx, db.PrefEnabledParams{SubjectType: kind, SubjectID: r.id, Type: m.Type})
				},
				func(q *db.Queries) {
					r.qh, r.quietErr = q.GetQuietHoursOf(ctx, db.GetQuietHoursOfParams{SubjectType: kind, SubjectID: r.id})
				})
		}
	}
	if err := q.Pipeline(ctx, calls...); err != nil {
		return err
	}
	vars, _ := json.Marshal(map[string]any{"title": m.Title, "body": m.Body, "deep_link": m.DeepLink, "data": json.RawMessage(raw)})
	rt := "notification"
	now := time.Now()
	var pushes []db.Call
	var pushErrs []error
	for _, r := range rs {
		if r.createErr != nil {
			return r.createErr
		}
		if r.tokErr != nil {
			return r.tokErr
		}
		if len(r.tokens) == 0 {
			continue
		}
		sendAfter := now
		if !locked {
			if r.prefErr != nil {
				return r.prefErr
			}
			if !r.on {
				continue
			}
			if r.quietErr == nil && r.qh.Enabled {
				sendAfter = afterQuiet(sendAfter, r.qh.Starts.Microseconds/60e6, r.qh.Ends.Microseconds/60e6)
			}
		}
		relID := r.id
		for _, t := range r.tokens {
			if t == nil {
				continue
			}
			p := db.QueuePushParams{Recipient: *t, TemplateKey: &m.Type, Variables: vars, Body: &m.Body,
				RelatedType: &rt, RelatedID: &relID, SendAfter: sendAfter}
			k := len(pushErrs)
			pushErrs = append(pushErrs, nil)
			pushes = append(pushes, func(q *db.Queries) { pushErrs[k] = q.QueuePush(ctx, p) })
		}
	}
	if len(pushes) == 0 {
		return nil
	}
	if err := q.Pipeline(ctx, pushes...); err != nil {
		return err
	}
	for _, err := range pushErrs {
		if err != nil {
			return err
		}
	}
	return nil
}

var jakarta = func() *time.Location {
	l, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return l
}()

// afterQuiet: bila sekarang dalam jam tenang [start, end) (menit sejak 00:00 WIB, boleh melewati tengah malam),
// kirim saat jam tenang berakhir.
func afterQuiet(now time.Time, start, end int64) time.Time {
	j := now.In(jakarta)
	cur := int64(j.Hour()*60 + j.Minute())
	in := (start <= end && cur >= start && cur < end) || (start > end && (cur >= start || cur < end))
	if !in {
		return now
	}
	day := time.Date(j.Year(), j.Month(), j.Day(), 0, 0, 0, 0, jakarta)
	t := day.Add(time.Duration(end) * time.Minute)
	if !t.After(j) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

// ---- Service: daftar & pengaturan notifikasi milik pemanggil ----

type Service struct{ Q *db.Queries }

type Settings struct {
	Types                map[string]bool
	QuietStart, QuietEnd string
	QuietEnabled         bool
}

// TypeLocked: jenis yang tidak bisa dimatikan.
func TypeLocked(t string) bool {
	for _, x := range PatientTypes {
		if x.Key == t {
			return x.Locked
		}
	}
	for _, x := range StaffTypes {
		if x.Key == t {
			return x.Locked
		}
	}
	return false
}

// FormulirBaru: pasien baru booking (form web / aplikasi) → lonceng & push ke semua admin dan terapis cabang.
// Dipanggil saat kiriman masuk menu Formulir: langsung (tanpa pembayaran online) atau setelah lunas.
func FormulirBaru(ctx context.Context, q *db.Queries, branchID, bookingID uuid.UUID, source, patient, service, when string, paid bool) error {
	ids, err := q.ClinicStaffIDs(ctx, &branchID)
	if err != nil || len(ids) == 0 {
		return err
	}
	from := "form web"
	if source == "patient_app" {
		from = "aplikasi"
	}
	body := patient + " · " + service
	if when != "" {
		body += " · " + when
	}
	if paid {
		body += " · sudah bayar"
	}
	return Staff(ctx, q, ids, Message{Type: "booking.new", Title: "Pasien baru booking (" + from + ")",
		Body: body + ". Setujui di Formulir.", DeepLink: "onelotus://klinik/formulir/" + bookingID.String(),
		Data: map[string]any{"booking_id": bookingID}})
}
