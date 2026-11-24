package db

// Ditulis manual (bukan sqlc): db/schema.sql belum lengkap sehingga `sqlc generate` belum bisa dijalankan.
//
// Lampiran `intake` = file yang diunggah pasien dari form booking web (rontgen). Saat diunggah belum ada booking,
// jadi owner_id sementara = id lampiran itu sendiri; setelah form dikirim, owner_id diganti id booking.

import (
	"context"
	"time"

	"github.com/google/uuid"
)

const claimIntakeAttachments = `UPDATE attachments SET owner_id = $2
WHERE id = ANY($1::uuid[]) AND owner_type = 'intake' AND owner_id = id AND status = 'uploaded'
  AND uploaded_by_type = $3 AND uploaded_by IS NOT DISTINCT FROM $4`

// ClaimIntakeAttachments: kaitkan unggahan ke booking. Hanya unggahan yang belum diklaim dan diunggah oleh
// pengunggah yang sama (form web: public/nil; aplikasi pasien: patient/id akun).
func (q *Queries) ClaimIntakeAttachments(ctx context.Context, ids []uuid.UUID, bookingID uuid.UUID, byType SubjectType, by *uuid.UUID) (int64, error) {
	tag, err := q.db.Exec(ctx, claimIntakeAttachments, ids, bookingID, byType, by)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

const orphanIntakeAttachments = `SELECT id, storage_path FROM attachments
WHERE owner_type = 'intake' AND owner_id = id AND created_at < $1 ORDER BY created_at LIMIT 200`

type OrphanAttachment struct {
	ID          uuid.UUID
	StoragePath string
}

// OrphanIntakeAttachments: unggahan form web yang tidak pernah dikirim (dibersihkan berkala).
func (q *Queries) OrphanIntakeAttachments(ctx context.Context, before time.Time) ([]OrphanAttachment, error) {
	rows, err := q.db.Query(ctx, orphanIntakeAttachments, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OrphanAttachment
	for rows.Next() {
		var a OrphanAttachment
		if err := rows.Scan(&a.ID, &a.StoragePath); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

const deleteAttachmentRow = `DELETE FROM attachments WHERE id = $1 AND owner_type = 'intake' AND owner_id = id`

// DeleteOrphanIntake: hapus baris unggahan yatim (objek storage sudah dihapus lebih dulu).
func (q *Queries) DeleteOrphanIntake(ctx context.Context, id uuid.UUID) error {
	_, err := q.db.Exec(ctx, deleteAttachmentRow, id)
	return err
}

const bookingOwner = `SELECT branch_id, patient_id FROM bookings WHERE id = $1`

// BookingOwner: cabang & pasien sebuah booking (cek hak lihat lampiran form web).
func (q *Queries) BookingOwner(ctx context.Context, id uuid.UUID) (branchID uuid.UUID, patientID *uuid.UUID, err error) {
	err = q.db.QueryRow(ctx, bookingOwner, id).Scan(&branchID, &patientID)
	return
}
