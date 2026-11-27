package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/db"
)

// VoidOpenInvoices: saat jadwal dibatalkan, tagihan sesi (dan DP booking bila [bookingID] diisi) yang belum
// dibayar sama sekali ikut dibatalkan supaya tidak menggantung sebagai "belum bayar" dan tidak bisa dibayar lagi.
// Tagihan yang sudah ada uang masuk atau sedang menunggu pembayaran tidak disentuh (perlu refund / ditangani kasir).
func VoidOpenInvoices(ctx context.Context, q *db.Queries, sessionID, bookingID *uuid.UUID, patientID *uuid.UUID,
	branchID uuid.UUID, reason string) error {
	if sessionID == nil && bookingID == nil {
		return nil
	}
	ids, err := q.CancelOpenInvoices(ctx, sessionID, bookingID, reason)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := Audit(ctx, q, AuditEntry{Action: "cancel", ObjectType: "invoice", ObjectID: id.String(),
			PatientID: patientID, BranchID: &branchID, Meta: map[string]any{"reason": reason, "auto": "session_cancelled"}}); err != nil {
			return err
		}
	}
	return nil
}
