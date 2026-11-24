package db

// Ditulis manual (bukan sqlc): penerima notifikasi "pasien baru booking" untuk menu staf versi Laravel.

import (
	"context"

	"github.com/google/uuid"
)

const clinicStaffIDs = `SELECT DISTINCT sr.staff_id FROM staff_roles sr JOIN staff s ON s.id = sr.staff_id
WHERE s.status = 'active' AND sr.role IN ('admin', 'owner', 'therapist')
  AND ($1::uuid IS NULL OR sr.branch_id = $1::uuid)`

// ClinicStaffIDs: admin & terapis aktif (di cabang bila diisi) — penerima notifikasi Formulir baru.
func (q *Queries) ClinicStaffIDs(ctx context.Context, branchID *uuid.UUID) ([]uuid.UUID, error) {
	rows, err := q.db.Query(ctx, clinicStaffIDs, branchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// FormulirBooking: kiriman form web / aplikasi yang belum disetujui (untuk notifikasi setelah lunas).
type FormulirBooking struct {
	ID          uuid.UUID
	BranchID    uuid.UUID
	Source      string
	PatientName string
	ServiceName string
}

const formulirBookingOfSession = `SELECT b.id, b.branch_id, b.source::text, coalesce(p.name, b.guest->>'name', '-'), sv.name
FROM bookings b JOIN services sv ON sv.id = b.service_id LEFT JOIN patients p ON p.id = b.patient_id
WHERE b.session_id = $1 AND b.approved_at IS NULL AND b.source IN ('website', 'patient_app')
LIMIT 1`

func (q *Queries) FormulirBookingOfSession(ctx context.Context, sessionID uuid.UUID) (FormulirBooking, error) {
	var f FormulirBooking
	err := q.db.QueryRow(ctx, formulirBookingOfSession, sessionID).Scan(&f.ID, &f.BranchID, &f.Source, &f.PatientName, &f.ServiceName)
	return f, err
}
