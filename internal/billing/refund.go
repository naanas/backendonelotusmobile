package billing

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
)

type RefundInput struct {
	Kind              string
	Amount            int64
	ReasonCode        string
	Note              *string
	Method            string
	ProofAttachmentID *uuid.UUID
}

type Impact struct {
	PackageSessionsReturned int   `json:"package_sessions_returned"`
	PointsReturned          int   `json:"points_returned"`
	PointsRevoked           int   `json:"points_revoked"`
	CommissionDelta         int64 `json:"commission_delta"`
}

// Refund (§7.3): di bawah refund_approval_threshold langsung diproses; di atasnya → approval owner.
func (s *Service) Refund(ctx context.Context, invoiceID uuid.UUID, in RefundInput) (db.Refund, error) {
	p := principal.From(ctx)
	var out db.Refund
	if !p.Can(principal.RefundsCreate) {
		return out, apperr.Forbidden("")
	}
	f := map[string]string{}
	if in.Kind != "full" && in.Kind != "partial" {
		f["kind"] = "Jenis refund: penuh atau sebagian."
	}
	in.ReasonCode = strings.TrimSpace(in.ReasonCode)
	if in.ReasonCode == "" {
		f["reason_code"] = "Pilih alasan refund."
	}
	switch in.Method {
	case "cash", "transfer_manual", "package_quota", "points":
	case "gateway":
		// Tripay closed payment tidak mendukung refund otomatis.
		return out, apperr.Conflict("refund_not_supported", "Refund QRIS/VA tidak bisa otomatis. Catat pengembalian manual (tunai/transfer).")
	default:
		f["method"] = "Metode refund tidak dikenal."
	}
	if in.Method == "transfer_manual" && in.ProofAttachmentID == nil {
		f["proof_attachment_id"] = "Unggah bukti transfer refund."
	}
	if len(f) > 0 {
		return out, apperr.Validation(f)
	}
	var process bool
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		inv, err := q.GetInvoiceForUpdate(ctx, invoiceID)
		if app.IsNoRows(err) || (err == nil && !p.InBranch(inv.BranchID)) {
			return apperr.NotFound("Tagihan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		switch inv.Status {
		case db.InvoiceStatusPaid, db.InvoiceStatusPartiallyPaid, db.InvoiceStatusPartiallyRefunded:
		default:
			return apperr.Conflict("invalid_transition", "Hanya tagihan yang sudah dibayar yang bisa direfund.")
		}
		if err := s.closedFor(ctx, q, inv); err != nil {
			return err
		}
		refundable := inv.PaidAmount - inv.RefundedAmount
		if in.Kind == "full" {
			in.Amount = refundable
		}
		if in.Amount <= 0 || in.Amount > refundable {
			return apperr.Field("amount", "Nominal refund melebihi yang sudah dibayar.")
		}
		var th struct {
			Amount int64 `json:"amount"`
		}
		_, _ = s.d.ConfigValue(ctx, "refund_approval_threshold", &th)
		process = p.Can(principal.ApprovalsDecide) || th.Amount <= 0 || in.Amount <= th.Amount
		status := db.RefundStatusRequested
		if process {
			status = db.RefundStatusApproved
		}
		out, err = q.CreateRefund(ctx, db.CreateRefundParams{InvoiceID: inv.ID, Kind: db.RefundKind(in.Kind), Amount: in.Amount,
			ReasonCode: in.ReasonCode, Note: in.Note, Method: in.Method, ProofAttachmentID: in.ProofAttachmentID,
			Impact: json.RawMessage("{}"), Status: status, RequestedBy: p.ID})
		if err != nil {
			return err
		}
		if process {
			if out, err = s.processRefund(ctx, q, out); err != nil {
				return err
			}
		} else if err := s.requestApproval(ctx, q, db.ApprovalTypeRefund, inv.BranchID, "refund", out.ID, map[string]any{
			"invoice_number": inv.Number, "amount": in.Amount, "reason_code": in.ReasonCode, "note": in.Note, "method": in.Method}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "refund", ObjectType: "invoice", ObjectID: inv.ID.String(),
			PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"refund_id": out.ID, "amount": in.Amount, "status": out.Status}})
	})
	return out, err
}

// processRefund: tagihan, paket, poin, komisi negatif (§8). Dipanggil dalam transaksi.
func (s *Service) processRefund(ctx context.Context, q *db.Queries, r db.Refund) (db.Refund, error) {
	p := principal.From(ctx)
	inv, err := q.GetInvoiceForUpdate(ctx, r.InvoiceID)
	if err != nil {
		return r, err
	}
	var imp Impact
	pays, err := q.ListInvoicePayments(ctx, inv.ID)
	if err != nil {
		return r, err
	}
	if r.Method == "package_quota" {
		for _, y := range pays {
			if y.Status != db.PaymentStatusSucceeded || y.PackageOwnershipID == nil {
				continue
			}
			if po, err := q.ReverseUsageForPayment(ctx, &y.ID); err == nil {
				if _, err := q.ReturnOwnershipSession(ctx, po); err != nil {
					return r, err
				}
				imp.PackageSessionsReturned++
			} else if !app.IsNoRows(err) {
				return r, err
			}
		}
	}
	rules := s.points(ctx)
	if r.Method == "points" && rules.PointValue > 0 {
		pts := int32(r.Amount / rules.PointValue)
		if pts > 0 {
			if err := q.InsertPoints(ctx, db.InsertPointsParams{PatientID: inv.PatientID, Delta: pts, Reason: db.PointsReasonRedeemReversal,
				InvoiceID: &inv.ID, Note: ptr("refund")}); err != nil {
				return r, err
			}
			imp.PointsReturned = int(pts)
		}
	}
	// Poin yang didapat dari tagihan ini dicabut sebanding nominal refund.
	if earned, err := q.PointsEarnedOnInvoice(ctx, &inv.ID); err != nil {
		return r, err
	} else if earned > 0 && inv.PaidAmount > 0 {
		revoke := int32(int64(earned) * r.Amount / inv.PaidAmount)
		if revoke > 0 {
			if err := q.InsertPoints(ctx, db.InsertPointsParams{PatientID: inv.PatientID, Delta: -revoke, Reason: db.PointsReasonRefundReversal,
				InvoiceID: &inv.ID, Note: ptr("refund")}); err != nil {
				return r, err
			}
			imp.PointsRevoked = int(revoke)
		}
	}
	// Komisi terkait dikurangi sebanding (baris negatif).
	comms, err := q.SessionCommissions(ctx, db.SessionCommissionsParams{InvoiceID: &inv.ID, SessionID: inv.SessionID})
	if err != nil {
		return r, err
	}
	for _, c := range comms {
		if c.Amount <= 0 || c.RefundID != nil || inv.Total <= 0 {
			continue
		}
		delta := -c.Amount * r.Amount / inv.Total
		if delta == 0 {
			continue
		}
		basis, _ := json.Marshal(map[string]any{"refund_id": r.ID, "of_commission": c.ID})
		if err := q.InsertCommission(ctx, db.InsertCommissionParams{StaffID: c.StaffID, SessionID: c.SessionID, InvoiceID: &inv.ID,
			RefundID: &r.ID, Period: time.Date(s.d.Now().In(Jakarta).Year(), s.d.Now().In(Jakarta).Month(), 1, 0, 0, 0, 0, time.UTC),
			Amount: delta, Basis: basis}); err != nil {
			return r, err
		}
		imp.CommissionDelta += delta
	}
	if inv, err = q.AddInvoiceRefunded(ctx, db.AddInvoiceRefundedParams{ID: inv.ID, Amount: r.Amount}); err != nil {
		return r, err
	}
	if inv.Kind == db.InvoiceKindPackage && inv.Status == db.InvoiceStatusRefunded {
		if err := q.RefundOwnershipsForInvoice(ctx, &inv.ID); err != nil {
			return r, err
		}
	}
	raw, _ := json.Marshal(imp)
	var by *uuid.UUID
	if p.IsStaff() {
		by = &p.ID
	}
	return q.SetRefundStatus(ctx, db.SetRefundStatusParams{ID: r.ID, Status: db.RefundStatusProcessed, Impact: raw, ProcessedBy: by})
}

// DecideRefund: hook approval jenis refund.
func (s *Service) DecideRefund(ctx context.Context, q *db.Queries, a db.Approval, approve bool) error {
	r, err := q.GetRefundForUpdate(ctx, a.SubjectID)
	if err != nil {
		return err
	}
	if r.Status != db.RefundStatusRequested {
		return apperr.Conflict("conflict", "Refund ini sudah diputuskan.")
	}
	if !approve {
		_, err := q.SetRefundStatus(ctx, db.SetRefundStatusParams{ID: r.ID, Status: db.RefundStatusRejected, ApprovalID: &a.ID})
		return err
	}
	if r, err = q.SetRefundStatus(ctx, db.SetRefundStatusParams{ID: r.ID, Status: db.RefundStatusApproved, ApprovalID: &a.ID}); err != nil {
		return err
	}
	_, err = s.processRefund(ctx, q, r)
	return err
}

// DecideDiscount: hook approval jenis manual_discount.
func (s *Service) DecideDiscount(ctx context.Context, q *db.Queries, a db.Approval, approve bool) error {
	inv, err := q.GetInvoiceForUpdate(ctx, a.SubjectID)
	if err != nil {
		return err
	}
	if inv.ManualDiscountStatus == nil || *inv.ManualDiscountStatus != "pending_approval" {
		return apperr.Conflict("conflict", "Diskon ini sudah diputuskan.")
	}
	st := map[bool]string{true: "approved", false: "rejected"}[approve]
	_, err = s.recalc(ctx, q, inv, &discountChange{setManual: true, manualAmount: inv.ManualDiscount,
		manualReason: inv.ManualDiscountReason, manualStatus: st})
	return err
}

func (s *Service) Refunds(ctx context.Context, status *string, from, to *time.Time) ([]db.Refund, error) {
	p := principal.From(ctx)
	if !p.Can(principal.RefundsCreate) && !p.Can(principal.BillingRead) {
		return nil, apperr.Forbidden("")
	}
	params := db.ListRefundsParams{BranchID: p.BranchID, Status: status}
	if from != nil {
		f := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, Jakarta)
		params.FromAt = &f
	}
	if to != nil {
		t := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, Jakarta).AddDate(0, 0, 1)
		params.ToAt = &t
	}
	return s.d.Q.ListRefunds(ctx, params)
}

// ---- piutang (KS-18) ----

func (s *Service) Receivables(ctx context.Context, minAge int, cursor *string, limit *int) ([]db.ListReceivablesRow, page.Info, error) {
	p := principal.From(ctx)
	if !p.Can(principal.BillingRead) {
		return nil, page.Info{}, apperr.Forbidden("")
	}
	c, err := page.Decode(cursor)
	if err != nil {
		return nil, page.Info{}, err
	}
	lim := page.Limit(limit)
	rows, err := s.d.Q.ListReceivables(ctx, db.ListReceivablesParams{BranchID: p.BranchID, MinAgeDays: int32(max(minAge, 0)),
		BeforeAt: c.At, BeforeID: c.ID, Lim: int32(lim + 1)})
	if err != nil {
		return nil, page.Info{}, err
	}
	rows, info := page.Trim(rows, lim, func(r db.ListReceivablesRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
	return rows, info, nil
}

// Remind: antre pengingat WA (maks 1×/7 hari per pasien untuk pengingat sejenis, §11). Hasil: jumlah terkirim.
func (s *Service) Remind(ctx context.Context, ids []uuid.UUID, templateKey *string) (int, error) {
	p := principal.From(ctx)
	if !p.Can(principal.BillingWrite) {
		return 0, apperr.Forbidden("")
	}
	key := "payment_reminder"
	if templateKey != nil && *templateKey != "" {
		key = *templateKey
	}
	sent := 0
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		for _, id := range ids {
			inv, err := q.GetInvoice(ctx, id)
			if app.IsNoRows(err) || (err == nil && !p.InBranch(inv.BranchID)) {
				continue
			}
			if err != nil {
				return err
			}
			pt, err := q.GetPatient(ctx, inv.PatientID)
			if err != nil {
				return err
			}
			if pt.Phone == nil {
				continue
			}
			if recent, err := q.RecentlyMessaged(ctx, db.RecentlyMessagedParams{Recipient: *pt.Phone, TemplateKey: &key}); err != nil {
				return err
			} else if recent {
				continue
			}
			vars, _ := json.Marshal(map[string]any{"nama": pt.Name, "tagihan": deref(inv.Number), "sisa": inv.Total - inv.PaidAmount})
			if err := q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: *pt.Phone, TemplateKey: &key,
				Variables: vars, RelatedType: ptr("invoice"), RelatedID: &inv.ID}); err != nil {
				return err
			}
			sent++
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "remind", ObjectType: "receivables", Meta: map[string]any{"count": sent}})
	})
	return sent, err
}

// ---- paket & poin pasien ----

func (s *Service) patientAccess(ctx context.Context, patientID uuid.UUID) error {
	p := principal.From(ctx)
	if p.Can(principal.BillingRead) || p.Can(principal.PatientsRead) {
		return nil
	}
	if p.Can(principal.PatientsReadAssigned) {
		ok, err := s.d.Q.PatientAssignedTo(ctx, db.PatientAssignedToParams{PatientID: patientID, TherapistID: &p.ID})
		if err != nil || ok {
			return err
		}
	}
	return apperr.NotFound("Pasien tidak ditemukan.")
}

func (s *Service) PatientPackages(ctx context.Context, patientID uuid.UUID) ([]db.ListPatientPackagesRow, error) {
	if err := s.patientAccess(ctx, patientID); err != nil {
		return nil, err
	}
	return s.d.Q.ListPatientPackages(ctx, patientID)
}

type PointsSummary struct {
	Balance       int32
	ValueRupiah   int64
	Expiring      []db.ExpiringPointsRow
	History       []db.PointsHistoryRow
	ReferralCode  *string
	ReferralCount int
}

func (s *Service) PatientPoints(ctx context.Context, patientID uuid.UUID) (*PointsSummary, error) {
	p := principal.From(ctx)
	if p.IsStaff() {
		if !p.Can(principal.BillingRead) {
			return nil, apperr.Forbidden("")
		}
	}
	q := s.d.Q
	out := &PointsSummary{}
	var err error
	if out.Balance, err = q.PointsBalance(ctx, patientID); err != nil {
		return nil, err
	}
	out.ValueRupiah = int64(out.Balance) * s.points(ctx).PointValue
	if out.Expiring, err = q.ExpiringPoints(ctx, patientID); err != nil {
		return nil, err
	}
	if out.History, err = q.PointsHistory(ctx, patientID); err != nil {
		return nil, err
	}
	pt, err := q.GetPatient(ctx, patientID)
	if err != nil {
		return nil, err
	}
	out.ReferralCode = pt.ReferralCode
	_ = s.d.Pool.QueryRow(ctx, `SELECT count(*) FROM referrals WHERE referrer_patient_id = $1 AND status = 'rewarded'`, patientID).Scan(&out.ReferralCount)
	return out, nil
}
