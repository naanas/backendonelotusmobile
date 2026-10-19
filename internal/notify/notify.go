// Package notify: notifikasi in-app (UM-09/PS-17) + daftar jenis & pengaturan (UM-13).
// Push/WA lewat message_outbox dikirim worker (fase 2); di sini baris notifications saja.
package notify

import (
	"context"
	"encoding/json"
	"fmt"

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
	}
	return nil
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
