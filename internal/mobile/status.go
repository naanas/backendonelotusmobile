package mobile

import (
	"context"
	"fmt"
	"time"
)

// statusRules: perpindahan status sesi yang sah (§6.2) dan peran yang boleh melakukannya (§7).
//
//	Menunggu konfirmasi ─Terima→ Dijadwalkan ─Tandai hadir→ Hadir ─Mulai→ Berjalan ─Selesai→ Selesai → Belum bayar → Lunas
//	        └Tolak→ Dibatalkan       └Batal / Tidak datang            └Tidak datang
//
// Peran terapis hanya berlaku untuk sesi miliknya sendiri. Dijadwalkan → Berjalan hanya untuk home visit
// (check-in di lokasi, TR-09). Selesai → Belum bayar/Lunas sementara diset kasir sampai modul bayar (Fase 2).
var statusRules = map[string]map[string][]string{
	"awaiting_confirmation": {
		"scheduled": {RoleKasir, RoleOwner},
		"cancelled": {RoleKasir, RoleOwner},
	},
	"scheduled": {
		"arrived":   {RoleTerapis, RoleKasir, RoleOwner},
		"running":   {RoleTerapis},
		"no_show":   {RoleTerapis, RoleKasir, RoleOwner},
		"cancelled": {RoleKasir, RoleOwner},
	},
	"arrived": {
		"running":   {RoleTerapis},
		"no_show":   {RoleTerapis, RoleKasir, RoleOwner},
		"cancelled": {RoleKasir, RoleOwner},
	},
	"running": {
		"done": {RoleTerapis},
	},
	"done": {
		"unpaid": {RoleKasir, RoleOwner},
		"paid":   {RoleKasir, RoleOwner},
	},
	"unpaid": {
		"paid": {RoleKasir, RoleOwner},
	},
}

var statusLabels = map[string]string{
	"awaiting_confirmation": "Menunggu konfirmasi", "scheduled": "Dijadwalkan", "arrived": "Hadir",
	"running": "Berjalan", "done": "Selesai", "unpaid": "Belum bayar", "paid": "Lunas",
	"no_show": "Tidak datang", "cancelled": "Dibatalkan",
}

// canTransition: apakah [u] boleh memindahkan sesi [s] ke [to].
func canTransition(u *StaffUser, s *Session, to string) bool {
	roles, ok := statusRules[s.Status][to]
	if !ok {
		return false
	}
	if s.Status == "scheduled" && to == "running" && s.HomeVisit == nil {
		return false
	}
	for _, r := range roles {
		if r == RoleTerapis {
			if u.Has(RoleTerapis) && s.TherapistID == u.ID {
				return true
			}
			continue
		}
		if u.Has(r) && u.InBranch(s.BranchID) {
			return true
		}
	}
	return false
}

// errTransition = perpindahan status tidak sah dari status sesi saat ini.
type errTransition struct{ from, to string }

func (e *errTransition) Error() string {
	if e.from == "scheduled" && e.to == "running" {
		return "Mulai sesi setelah pasien ditandai hadir."
	}
	if e.from == "arrived" && e.to == "done" || e.from == "scheduled" && e.to == "done" {
		return "Mulai sesi dulu sebelum menyelesaikannya."
	}
	return fmt.Sprintf("Sesi berstatus %s, tidak bisa diubah ke %s.", statusLabels[e.from], statusLabels[e.to])
}

var (
	// Kiriman outbox lebih tua dari perubahan status terakhir di server.
	errStaleStatus = &errUser{"status", "Status sesi sudah diubah lebih dulu oleh orang lain."}
	// TR-01: hanya 1 sesi berjalan per terapis.
	errOtherRunning = &errUser{"status", "Selesaikan sesi yang sedang berjalan dulu. Hanya 1 sesi berjalan."}
	// Constraint bentrok jadwal terapis / ruang.
	errSlotTaken = &errUser{"start_at", "Slot ini sudah terisi sesi lain. Pilih jam lain."}
)

// setSessionStatus memindahkan status sesi di dalam transaksi dengan baris dikunci.
// Kiriman ulang dengan status yang sama = sukses tanpa perubahan (outbox idempoten).
// Waktu kejadian [at] dari HP; kiriman yang lebih tua dari status terakhir ditolak (errStaleStatus).
// Saat sesi selesai, tagihan Draft dibentuk dari layanan sesi (§6.4.1).
func (s *Store) setSessionStatus(ctx context.Context, u *StaffUser, id, to string, at time.Time, reason *string, a actor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var cur Session
	var statusAt *time.Time
	var homeVisit []byte
	err = tx.QueryRow(ctx, `
		SELECT status, status_at, therapist_id::text, branch_id, home_visit
		FROM mobile.sessions WHERE id = $1 FOR UPDATE
	`, id).Scan(&cur.Status, &statusAt, &cur.TherapistID, &cur.BranchID, &homeVisit)
	if err != nil {
		return noRows(err)
	}
	if len(homeVisit) > 0 && string(homeVisit) != "null" {
		cur.HomeVisit = &HomeVisit{}
	}
	if cur.Status == to {
		return nil
	}
	if statusAt != nil && at.Before(*statusAt) {
		return errStaleStatus
	}
	if _, ok := statusRules[cur.Status][to]; !ok {
		return &errTransition{from: cur.Status, to: to}
	}
	if !canTransition(u, &cur, to) {
		return errForbidden
	}
	if to == "running" {
		var other bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM mobile.sessions WHERE therapist_id = $1 AND status = 'running' AND id <> $2)
		`, mustID(cur.TherapistID), id).Scan(&other); err != nil {
			return err
		}
		if other {
			return errOtherRunning
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE mobile.sessions SET
			status        = $2,
			status_at     = $3,
			status_reason = $4,
			needs_action  = CASE WHEN $2 IN ('cancelled','no_show') THEN false ELSE needs_action END,
			arrived_at    = CASE WHEN $2 = 'arrived' THEN coalesce(arrived_at, $3) ELSE arrived_at END,
			started_at    = CASE WHEN $2 = 'running' THEN coalesce(started_at, $3) ELSE started_at END,
			ended_at      = CASE WHEN $2 = 'done'    THEN coalesce(ended_at, $3)   ELSE ended_at END,
			updated_at    = now()
		WHERE id = $1
	`, id, to, at, reason)
	switch pgConstraint(err) {
	case "idx_sessions_one_running":
		return errOtherRunning
	case "sessions_no_therapist_overlap", "sessions_no_room_overlap":
		return errSlotTaken
	}
	if err != nil {
		return err
	}
	if to == "done" {
		_, err = tx.Exec(ctx, `
			INSERT INTO mobile.invoices (session_id, patient_id, items, total)
			SELECT s.id, s.patient_id, jsonb_build_array(jsonb_build_object('label', sv.name, 'amount', sv.price)), sv.price
			FROM mobile.sessions s JOIN mobile.services sv ON sv.id = s.service_id
			WHERE s.id = $1
			ON CONFLICT (session_id) DO NOTHING
		`, id)
		if err != nil {
			return err
		}
	}
	if err := audit(ctx, tx, a, "session.status", "session", id, map[string]any{
		"from": cur.Status, "to": to, "at": at.UTC(), "reason": reason,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
