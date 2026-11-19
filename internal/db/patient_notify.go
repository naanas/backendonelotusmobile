package db

// Ditulis manual (bukan sqlc): db/schema.sql belum lengkap sehingga `sqlc generate` belum bisa dijalankan.

import (
	"context"

	"github.com/google/uuid"
)

const patientAccountIDs = `SELECT id FROM patient_accounts WHERE patient_id = $1 AND deleted_at IS NULL`

// PatientAccountIDs: akun aplikasi milik pasien (penerima notifikasi lonceng).
func (q *Queries) PatientAccountIDs(ctx context.Context, patientID uuid.UUID) ([]uuid.UUID, error) {
	return q.uuids(ctx, patientAccountIDs, patientID)
}

const patientAccountIDsBySession = `SELECT pa.id FROM patient_accounts pa JOIN sessions se ON se.patient_id = pa.patient_id
WHERE se.id = $1 AND pa.deleted_at IS NULL`

// PatientAccountIDsBySession: akun aplikasi pasien pemilik sesi.
func (q *Queries) PatientAccountIDsBySession(ctx context.Context, sessionID uuid.UUID) ([]uuid.UUID, error) {
	return q.uuids(ctx, patientAccountIDsBySession, sessionID)
}

func (q *Queries) uuids(ctx context.Context, sql string, arg any) ([]uuid.UUID, error) {
	rows, err := q.db.Query(ctx, sql, arg)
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

const clearPushToken = `UPDATE auth_sessions SET push_token = NULL WHERE push_token = $1`

// ClearPushToken: token FCM yang ditolak (UNREGISTERED) dilepas dari semua sesi.
func (q *Queries) ClearPushToken(ctx context.Context, token string) error {
	_, err := q.db.Exec(ctx, clearPushToken, token)
	return err
}
