package db

// Ditulis manual (bukan sqlc): batalkan tagihan yang belum dibayar saat jadwal dibatalkan.

import (
	"context"

	"github.com/google/uuid"
)

// Hanya tagihan yang aman dibatalkan: draft/belum bayar, belum ada uang masuk, dan tidak sedang menunggu
// pembayaran (VA/QRIS aktif atau transfer menunggu verifikasi) — supaya pembayaran yang datang belakangan
// tidak jatuh ke tagihan yang sudah batal. Tagihan DP booking ikut bila [bookingID] diisi.
const cancelOpenInvoices = `UPDATE invoices i
SET status = 'cancelled', cancelled_at = now(), cancel_reason = $3, updated_at = now(), version = i.version + 1
WHERE (i.session_id = $1::uuid OR i.id = (SELECT b.dp_invoice_id FROM bookings b WHERE b.id = $2::uuid))
  AND i.status IN ('draft', 'unpaid') AND i.paid_amount = 0
  AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.invoice_id = i.id AND p.status IN ('pending', 'awaiting_verification'))
RETURNING i.id`

// CancelOpenInvoices membatalkan tagihan terbuka milik sesi [sessionID] (dan DP booking [bookingID] bila diisi).
// Mengembalikan id tagihan yang dibatalkan (untuk audit).
func (q *Queries) CancelOpenInvoices(ctx context.Context, sessionID, bookingID *uuid.UUID, reason string) ([]uuid.UUID, error) {
	rows, err := q.db.Query(ctx, cancelOpenInvoices, sessionID, bookingID, reason)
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
