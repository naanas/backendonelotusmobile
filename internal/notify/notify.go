// Package notify: notifikasi in-app (UM-09/PS-17) + daftar jenis & pengaturan (UM-13).
// Push/WA lewat message_outbox dikirim worker (fase 2); di sini baris notifications saja.
package notify

import (
	"context"
	"encoding/json"
	"fmt"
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
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := q.CreateNotification(ctx, db.CreateNotificationParams{RecipientType: kind, RecipientID: id, Type: m.Type,
			Title: m.Title, Body: m.Body, DeepLink: link, Data: raw}); err != nil {
			return err
		}
		if err := queuePush(ctx, q, kind, id, m, raw); err != nil {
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

// queuePush: push ke setiap perangkat penerima lewat message_outbox (§11). Pengaturan & jam tenang dihormati
// kecuali jenis terkunci (keamanan, persetujuan, pembayaran).
func queuePush(ctx context.Context, q *db.Queries, kind db.SubjectType, id uuid.UUID, m Message, data json.RawMessage) error {
	tokens, err := q.PushTokensOf(ctx, db.PushTokensOfParams{SubjectType: kind, SubjectID: id})
	if err != nil || len(tokens) == 0 {
		return err
	}
	sendAfter := time.Now()
	if !TypeLocked(m.Type) {
		on, err := q.PrefEnabled(ctx, db.PrefEnabledParams{SubjectType: kind, SubjectID: id, Type: m.Type})
		if err != nil {
			return err
		}
		if !on {
			return nil
		}
		if qh, err := q.GetQuietHoursOf(ctx, db.GetQuietHoursOfParams{SubjectType: kind, SubjectID: id}); err == nil && qh.Enabled {
			sendAfter = afterQuiet(sendAfter, qh.Starts.Microseconds/60e6, qh.Ends.Microseconds/60e6)
		}
	}
	vars, _ := json.Marshal(map[string]any{"title": m.Title, "body": m.Body, "deep_link": m.DeepLink, "data": json.RawMessage(data)})
	rt := "notification"
	for _, t := range tokens {
		if t == nil {
			continue
		}
		if err := q.QueuePush(ctx, db.QueuePushParams{Recipient: *t, TemplateKey: &m.Type, Variables: vars, Body: &m.Body,
			RelatedType: &rt, RelatedID: &id, SendAfter: sendAfter}); err != nil {
			return err
		}
	}
	return nil
}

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

// Owners: semua owner aktif (opsional per cabang) — penerima approval.new.
func Owners(ctx context.Context, q *db.Queries, branch *uuid.UUID) ([]uuid.UUID, error) {
	return q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleOwner, BranchID: branch})
}

// ---- Service: daftar & pengaturan notifikasi milik pemanggil ----

type Service struct{ Q *db.Queries }

type Settings struct {
	Types                map[string]bool
	QuietStart, QuietEnd string
	QuietEnabled         bool
}

func (s *Service) Settings(ctx context.Context, kind db.SubjectType, id uuid.UUID) (Settings, error) {
	out := Settings{Types: map[string]bool{}, QuietStart: "21:00", QuietEnd: "07:00"}
	prefs, err := s.Q.ListNotificationPrefs(ctx, db.ListNotificationPrefsParams{SubjectType: kind, SubjectID: id})
	if err != nil {
		return out, err
	}
	for _, p := range prefs {
		out.Types[p.Type] = p.Enabled
	}
	qh, err := s.Q.GetQuietHours(ctx, db.GetQuietHoursParams{SubjectType: kind, SubjectID: id})
	if err == nil {
		out.QuietEnabled = qh.Enabled
		out.QuietStart, out.QuietEnd = clock(qh.Starts.Microseconds), clock(qh.Ends.Microseconds)
	}
	return out, nil
}

func clock(us int64) string {
	m := us / 60_000_000
	return fmt.Sprintf("%02d:%02d", m/60, m%60)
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

func KnownType(t string) bool {
	for _, x := range StaffTypes {
		if x.Key == t {
			return true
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
