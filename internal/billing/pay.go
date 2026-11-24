package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/events"
	"github.com/onelotuspt/api/internal/gateway"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

func notifyStaff(ctx context.Context, q *db.Queries, ids []uuid.UUID, typ, title, body, link string, data map[string]any) error {
	return notify.Staff(ctx, q, ids, notify.Message{Type: typ, Title: title, Body: body, DeepLink: link, Data: data})
}

type PayInput struct {
	ID                 *uuid.UUID
	Method             string
	Amount             int64
	CashReceived       *int64
	PackageOwnershipID *uuid.UUID
	Points             *int
	VaBank, Ewallet    *string
	BankName           *string
	ProofAttachmentID  *uuid.UUID
	Location           string
	OfflineCreatedAt   *time.Time
}

type PayResult struct {
	Payment db.GetPaymentRow
	Invoice *Detail
	Receipt *db.Receipt
}

var gatewayMethods = map[string]bool{"qris": true, "va": true, "ewallet": true, "payment_link": true}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (s *Service) Pay(ctx context.Context, invoiceID uuid.UUID, in PayInput) (*PayResult, error) {
	p := principal.From(ctx)
	switch {
	case p.IsStaff():
	case p.IsPatient() && p.PatientID != nil:
		// Pasien hanya bayar online (QRIS/VA/e-wallet) atau poin dari aplikasi (PS-14).
		if !gatewayMethods[in.Method] && in.Method != "points" {
			return nil, apperr.Field("method", "Metode tidak tersedia di aplikasi.")
		}
		in.Location = "online"
	default:
		return nil, apperr.Forbidden("")
	}
	var collector *uuid.UUID
	if p.IsStaff() {
		collector = &p.ID
	}
	payID := uuid.New()
	if in.ID != nil {
		payID = *in.ID
		// Sinkron ulang dari HP (tunai offline): pembayaran yang sama tidak dibuat dua kali.
		if prev, err := s.d.Q.GetPayment(ctx, payID); err == nil {
			if prev.InvoiceID != invoiceID {
				return nil, apperr.Conflict("idempotency_mismatch", "Id pembayaran sudah dipakai tagihan lain.")
			}
			return s.result(ctx, s.d.Q, payID)
		}
	}
	if in.Location == "" {
		in.Location = "clinic"
	}
	if !db.CollectLocation(in.Location).Valid() {
		return nil, apperr.Field("collected_at_location", "Lokasi tidak dikenal.")
	}
	if !db.PaymentMethod(in.Method).Valid() {
		return nil, apperr.Field("method", "Metode tidak dikenal.")
	}
	if gatewayMethods[in.Method] && !s.gw.Enabled() {
		return nil, gateway.ErrDisabled
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		inv, err := q.GetInvoiceForUpdate(ctx, invoiceID)
		if app.IsNoRows(err) {
			return apperr.NotFound("Tagihan tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if p.IsPatient() {
			if inv.PatientID != *p.PatientID {
				return apperr.NotFound("Tagihan tidak ditemukan.")
			}
		} else {
			if err := canSee(p, q, ctx, inv); err != nil {
				return err
			}
			if !p.Can(principal.PaymentsCreate) && !p.Can(principal.TransitionStartFinish) {
				return apperr.Forbidden("")
			}
		}
		if inv.ManualDiscountStatus != nil && *inv.ManualDiscountStatus == "pending_approval" {
			return apperr.Conflict("discount_needs_approval", "Diskon menunggu persetujuan owner.")
		}
		switch inv.Status {
		case db.InvoiceStatusDraft:
			if p.IsPatient() {
				return apperr.Conflict("invalid_transition", "Tagihan belum diterbitkan klinik.")
			}
			if inv, err = s.issue(ctx, q, inv); err != nil {
				return err
			}
		case db.InvoiceStatusPaid:
			return apperr.Conflict("payment_double_guard", "Tagihan ini sudah lunas. Jangan tagih ulang.").
				WithDetails(map[string]any{"paid_at": inv.PaidAt})
		case db.InvoiceStatusUnpaid, db.InvoiceStatusPartiallyPaid, db.InvoiceStatusAwaitingPayment:
		default:
			return apperr.Conflict("invalid_transition", "Tagihan ini tidak bisa dibayar.")
		}
		if inv.Status == db.InvoiceStatusPaid { // tagihan Rp0
			return nil
		}
		if pending, err := q.PendingPaymentExists(ctx, inv.ID); err != nil {
			return err
		} else if pending {
			if p.IsPatient() && gatewayMethods[in.Method] {
				if prevs, err := q.ListInvoicePayments(ctx, inv.ID); err == nil {
					for _, prev := range prevs {
						if prev.Status == db.PaymentStatusPending {
							_, _ = q.SetPaymentStatus(ctx, db.SetPaymentStatusParams{ID: prev.ID, Status: db.PaymentStatusCancelled})
						}
					}
				}
			} else {
				return apperr.Conflict("payment_double_guard", "Masih ada pembayaran yang menunggu. Tunggu atau batalkan dulu.")
			}
		}
		today := day(s.d.Now())
		if p.IsStaff() && !p.HasRole(principal.Owner) {
			if closed, err := q.CashClosingExists(ctx, db.CashClosingExistsParams{BranchID: inv.BranchID, BusinessDate: today}); err != nil {
				return err
			} else if closed {
				return apperr.Conflict("cash_closed", "Kas hari ini sudah ditutup. Minta owner untuk mencatat.")
			}
		}
		balance := inv.Total - inv.PaidAmount
		if in.Method == "package" || in.Method == "points" {
			if in.Amount <= 0 || in.Amount > balance {
				in.Amount = balance
			}
		}
		if in.Amount <= 0 || in.Amount > balance {
			return apperr.Field("amount", fmt.Sprintf("Nominal 1–%d.", balance))
		}
		params := db.CreatePaymentParams{ID: payID, InvoiceID: inv.ID, Method: db.PaymentMethod(in.Method), Amount: in.Amount,
			Status: db.PaymentStatusPending, CollectedBy: collector, CollectedAtLocation: db.CollectLocation(in.Location),
			OfflineCreatedAt: in.OfflineCreatedAt}
		succeed := false
		switch in.Method {
		case "cash":
			received := in.Amount
			if in.CashReceived != nil {
				received = *in.CashReceived
			}
			if received < in.Amount {
				return apperr.Field("cash_received", "Uang diterima kurang dari nominal.")
			}
			change := received - in.Amount
			params.CashReceived, params.ChangeGiven = &received, &change
			succeed = true
		case "package":
			if in.PackageOwnershipID == nil {
				return apperr.Field("package_ownership_id", "Pilih paket pasien.")
			}
			po, err := q.GetOwnershipForUpdate(ctx, *in.PackageOwnershipID)
			if app.IsNoRows(err) || (err == nil && po.PatientID != inv.PatientID) {
				return apperr.Field("package_ownership_id", "Paket tidak ditemukan.")
			}
			if err != nil {
				return err
			}
			if po.Status != db.OwnershipStatusActive || po.SessionsUsed >= po.SessionsTotal || today.After(po.ExpiresOn) {
				return apperr.New(422, "package_empty", "Kuota paket habis. Pilih metode lain atau beli paket baru.")
			}
			params.PackageOwnershipID = &po.ID
			succeed = true
		case "points":
			rules := s.points(ctx)
			if rules.PointValue <= 0 {
				return apperr.Field("points", "Aturan poin belum diatur owner.")
			}
			pts := int32(0)
			if in.Points != nil {
				pts = int32(*in.Points)
			}
			if pts <= 0 {
				pts = int32((in.Amount + rules.PointValue - 1) / rules.PointValue)
			}
			bal, err := q.PointsBalance(ctx, inv.PatientID)
			if err != nil {
				return err
			}
			if pts > bal {
				return apperr.New(422, "points_insufficient", fmt.Sprintf("Poin belum cukup. Saldo: %d poin.", bal)).
					WithDetails(map[string]any{"balance": bal})
			}
			in.Amount = min(int64(pts)*rules.PointValue, balance)
			params.Amount, params.PointsUsed = in.Amount, &pts
			succeed = true
		case "transfer_manual":
			if in.BankName == nil || strings.TrimSpace(*in.BankName) == "" {
				return apperr.Field("bank_name", "Isi nama bank pengirim.")
			}
			if in.ProofAttachmentID == nil {
				return apperr.Field("proof_attachment_id", "Unggah bukti transfer.")
			}
			params.BankName, params.ProofAttachmentID = in.BankName, in.ProofAttachmentID
			params.Status = db.PaymentStatusAwaitingVerification
		default: // gateway
			params.Gateway = db.NullPaymentGateway{PaymentGateway: db.PaymentGatewayTripay, Valid: true}
			params.VaBank = in.VaBank
		}
		if _, err := q.CreatePayment(ctx, params); err != nil {
			if isUnique(err) {
				return apperr.Conflict("payment_double_guard", "Sudah ada pembayaran QR/VA yang menunggu.")
			}
			return err
		}
		switch {
		case succeed:
			if err := s.succeed(ctx, q, payID); err != nil {
				return err
			}
		case params.Gateway.Valid:
			if err := s.createGateway(ctx, q, inv, payID, in); err != nil {
				return err
			}
		default:
			if _, err := q.SetInvoiceStatus(ctx, db.SetInvoiceStatusParams{ID: inv.ID, Status: db.InvoiceStatusAwaitingPayment}); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "payment", ObjectType: "invoice", ObjectID: inv.ID.String(),
			PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"payment_id": payID, "method": in.Method, "amount": in.Amount}})
	})
	if err != nil {
		return nil, err
	}
	return s.result(ctx, s.d.Q, payID)
}

func (s *Service) createGateway(ctx context.Context, q *db.Queries, inv db.Invoice, payID uuid.UUID, in PayInput) error {
	channel, err := gateway.Channel(in.Method, in.VaBank, in.Ewallet)
	if err != nil {
		return err
	}
	pt, err := q.GetPatient(ctx, inv.PatientID)
	if err != nil {
		return err
	}
	expMin := 15
	_, _ = s.d.ConfigValue(ctx, "qris_expiry_min", &expMin)
	if in.Method != "qris" {
		expMin = 24 * 60 // VA/e-wallet/link: 1 hari
	}
	phone := ""
	if pt.Phone != nil {
		phone = *pt.Phone
	}
	// Biaya admin kanal dibebankan ke pasien: nominal di gateway = sisa tagihan + biaya.
	// Pembayaran di OneLotus tetap sebesar sisa tagihan (callback menerima nominal >= itu).
	fee := s.GatewayFee(ctx, channel, in.Amount)
	items := []gateway.Item{{SKU: deref(inv.Number), Name: "Tagihan " + deref(inv.Number), Price: in.Amount, Qty: 1}}
	if fee > 0 {
		items = append(items, gateway.Item{SKU: "ADMIN-FEE", Name: "Biaya admin", Price: fee, Qty: 1})
	}
	res, err := s.gw.Create(ctx, gateway.CreateRequest{Channel: channel, MerchantRef: deref(inv.Number) + "-" + payID.String()[:8],
		Amount: in.Amount + fee, Customer: pt.Name, Phone: phone, Email: s.CustomerEmail,
		Items:   items,
		Expires: s.d.Now().Add(time.Duration(expMin) * time.Minute)})
	if err != nil {
		return err
	}
	opt := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	exp := res.ExpiresAt
	if _, err := q.SetPaymentGateway(ctx, db.SetPaymentGatewayParams{ID: payID, GatewayRef: &res.Reference, GatewayPayload: res.Raw,
		QrString: opt(res.QRString), VaNumber: opt(res.PayCode), PaymentUrl: opt(res.CheckoutURL), ExpiresAt: &exp}); err != nil {
		return err
	}
	_, err = q.SetInvoiceStatus(ctx, db.SetInvoiceStatusParams{ID: inv.ID, Status: db.InvoiceStatusAwaitingPayment})
	return err
}

func (s *Service) result(ctx context.Context, q *db.Queries, payID uuid.UUID) (*PayResult, error) {
	pay, err := q.GetPayment(ctx, payID)
	if err != nil {
		return nil, err
	}
	inv, err := q.GetInvoice(ctx, pay.InvoiceID)
	if err != nil {
		return nil, err
	}
	d, err := s.detail(ctx, q, inv)
	if err != nil {
		return nil, err
	}
	return &PayResult{Payment: pay, Invoice: d, Receipt: d.Receipt}, nil
}

// succeed: pembayaran berhasil → tagihan (paid_amount, status) → paket/poin → bila lunas: struk, poin, dst.
// Hanya server yang menetapkan lunas (§7.2). Dipanggil dalam transaksi.
func (s *Service) succeed(ctx context.Context, q *db.Queries, payID uuid.UUID) error {
	pay, err := q.GetPaymentForUpdate(ctx, payID)
	if err != nil {
		return err
	}
	if pay.Status == db.PaymentStatusSucceeded {
		return nil
	}
	if pay, err = q.SetPaymentStatus(ctx, db.SetPaymentStatusParams{ID: payID, Status: db.PaymentStatusSucceeded}); err != nil {
		return err
	}
	inv, err := q.GetInvoiceForUpdate(ctx, pay.InvoiceID)
	if err != nil {
		return err
	}
	if pay.PackageOwnershipID != nil {
		if _, err := q.UseOwnership(ctx, *pay.PackageOwnershipID); err != nil {
			return err
		}
		if err := q.InsertPackageUsage(ctx, db.InsertPackageUsageParams{PackageOwnershipID: *pay.PackageOwnershipID,
			SessionID: inv.SessionID, PaymentID: &pay.ID}); err != nil {
			return err
		}
	}
	if pay.PointsUsed != nil && *pay.PointsUsed > 0 {
		if err := q.InsertPoints(ctx, db.InsertPointsParams{PatientID: inv.PatientID, Delta: -*pay.PointsUsed, Reason: db.PointsReasonRedeem,
			InvoiceID: &inv.ID, PaymentID: &pay.ID}); err != nil {
			return err
		}
	}
	paidAt := s.d.Now()
	if pay.PaidAt != nil {
		paidAt = *pay.PaidAt
	}
	if inv, err = q.AddInvoicePaid(ctx, db.AddInvoicePaidParams{ID: inv.ID, Amount: pay.Amount, BusinessDate: day(paidAt)}); err != nil {
		return err
	}
	s.bus.Publish(events.Event{Type: "payment.updated", BranchID: inv.BranchID, SubjectID: &inv.PatientID,
		Data: map[string]any{"payment_id": pay.ID, "invoice_id": inv.ID, "status": "succeeded", "invoice_status": inv.Status}})
	if inv.Status == db.InvoiceStatusPaid {
		return s.afterPaid(ctx, q, inv)
	}
	return nil
}

// afterPaid: struk berurutan, poin, paket aktif, voucher terpakai, notifikasi (§10 langkah 3).
func (s *Service) afterPaid(ctx context.Context, q *db.Queries, inv db.Invoice) error {
	if inv.VoucherID != nil && inv.VoucherDiscount > 0 {
		if err := q.InsertVoucherRedemption(ctx, db.InsertVoucherRedemptionParams{VoucherID: *inv.VoucherID, InvoiceID: inv.ID,
			PatientID: inv.PatientID, Amount: inv.VoucherDiscount}); err != nil {
			return err
		}
	}
	if inv.PointsUsed > 0 {
		if err := q.InsertPoints(ctx, db.InsertPointsParams{PatientID: inv.PatientID, Delta: -inv.PointsUsed, Reason: db.PointsReasonRedeem,
			InvoiceID: &inv.ID, Note: ptr("potongan poin di tagihan")}); err != nil {
			return err
		}
	}
	if inv.Kind == db.InvoiceKindPackage {
		if err := q.ActivateOwnershipsForInvoice(ctx, &inv.ID); err != nil {
			return err
		}
	}
	// Poin: floor(dibayar non-poin / earn_per_rupiah) (§8 Poin).
	earned := int32(0)
	rules := s.points(ctx)
	pays, err := q.ListInvoicePayments(ctx, inv.ID)
	if err != nil {
		return err
	}
	if rules.EarnPerRupiah > 0 {
		var nonPoints int64
		for _, y := range pays {
			if y.Status == db.PaymentStatusSucceeded && y.Method != db.PaymentMethodPoints && y.Method != db.PaymentMethodPackage {
				nonPoints += y.Amount
			}
		}
		earned = int32(nonPoints / rules.EarnPerRupiah)
		if earned > 0 {
			var exp *time.Time
			if rules.ExpiryDays > 0 {
				e := s.d.Now().AddDate(0, 0, rules.ExpiryDays)
				exp = &e
			}
			if err := q.InsertPoints(ctx, db.InsertPointsParams{PatientID: inv.PatientID, Delta: earned, Reason: db.PointsReasonEarn,
				InvoiceID: &inv.ID, ExpiresAt: exp}); err != nil {
				return err
			}
		}
	}
	rc, err := s.createReceipt(ctx, q, inv, pays, earned)
	if err != nil {
		return err
	}
	if err := notifyPaid(ctx, q, inv, rc); err != nil {
		return err
	}
	if s.OnPaid != nil {
		if err := s.OnPaid(ctx, q, inv); err != nil {
			return err
		}
	}
	// Booking form web / aplikasi yang baru lunas → masuk menu Formulir → beri tahu admin & terapis.
	if inv.SessionID != nil {
		if fb, err := q.FormulirBookingOfSession(ctx, *inv.SessionID); err == nil {
			when := ""
			if v, err := q.GetSessionView(ctx, *inv.SessionID); err == nil {
				when = v.Session.ScheduledStart.In(jakartaTZ).Format("02/01 15:04")
			}
			if err := notify.FormulirBaru(ctx, q, fb.BranchID, fb.ID, fb.Source, fb.PatientName, fb.ServiceName, when, true); err != nil {
				return err
			}
		} else if !app.IsNoRows(err) {
			return err
		}
	}
	cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &inv.BranchID})
	if err != nil {
		return err
	}
	pt, _ := q.GetPatient(ctx, inv.PatientID)
	return notifyStaff(ctx, q, cashiers, "payment.paid", "Pembayaran berhasil", fmt.Sprintf("%s · %s lunas.", pt.Name, deref(inv.Number)),
		"onelotus://invoices/"+inv.ID.String(), map[string]any{"invoice_id": inv.ID})
}

func ptr[T any](v T) *T { return &v }

var jakartaTZ = time.FixedZone("WIB", 7*3600)

// recompute: status tagihan setelah pembayaran menunggu gagal/kedaluwarsa/dibatalkan.
func recompute(ctx context.Context, q *db.Queries, invoiceID uuid.UUID) error {
	inv, err := q.GetInvoiceForUpdate(ctx, invoiceID)
	if err != nil {
		return err
	}
	if inv.Status != db.InvoiceStatusAwaitingPayment {
		return nil
	}
	if pending, err := q.PendingPaymentExists(ctx, invoiceID); err != nil || pending {
		return err
	}
	st := db.InvoiceStatusUnpaid
	if inv.PaidAmount > 0 {
		st = db.InvoiceStatusPartiallyPaid
	}
	_, err = q.SetInvoiceStatus(ctx, db.SetInvoiceStatusParams{ID: invoiceID, Status: st})
	return err
}

func (s *Service) endPayment(ctx context.Context, q *db.Queries, payID uuid.UUID, st db.PaymentStatus, reason *string) error {
	pay, err := q.SetPaymentStatus(ctx, db.SetPaymentStatusParams{ID: payID, Status: st, Reason: reason})
	if err != nil {
		return err
	}
	if err := recompute(ctx, q, pay.InvoiceID); err != nil {
		return err
	}
	inv, err := q.GetInvoice(ctx, pay.InvoiceID)
	if err == nil {
		s.bus.Publish(events.Event{Type: "payment.updated", BranchID: inv.BranchID, SubjectID: &inv.PatientID,
			Data: map[string]any{"payment_id": payID, "invoice_id": inv.ID, "status": st}})
		if err := notifyPaymentEnded(ctx, q, inv, pay, st); err != nil {
			return err
		}
		if st == db.PaymentStatusFailed {
			cashiers, _ := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &inv.BranchID})
			_ = notifyStaff(ctx, q, cashiers, "payment.failed", "Pembayaran gagal", deref(inv.Number)+" belum lunas.",
				"onelotus://invoices/"+inv.ID.String(), map[string]any{"invoice_id": inv.ID})
		}
	}
	return nil
}

// notifyPaid: lonceng pasien saat tagihan lunas (+ paket aktif untuk tagihan paket).
func notifyPaid(ctx context.Context, q *db.Queries, inv db.Invoice, rc db.Receipt) error {
	m := notify.Message{Type: "payment.paid", Title: "Pembayaran berhasil",
		Body:     fmt.Sprintf("Pembayaran %s sebesar %s sudah kami terima. Struk tersedia.", deref(inv.Number), rupiah(inv.Total)),
		DeepLink: "onelotus://pasien/struk?id=" + rc.ID.String(), Data: map[string]any{"invoice_id": inv.ID, "receipt_id": rc.ID}}
	if err := notify.ToPatient(ctx, q, inv.PatientID, m); err != nil {
		return err
	}
	if inv.Kind != db.InvoiceKindPackage {
		return nil
	}
	return notify.ToPatient(ctx, q, inv.PatientID, notify.Message{Type: "package.activated", Title: "Paket Anda sudah aktif",
		Body: "Sisa sesi dan masa berlaku bisa dilihat di Paket & pembayaran.", DeepLink: "onelotus://pasien/paket",
		Data: map[string]any{"invoice_id": inv.ID}})
}

// notifyPaymentEnded: lonceng pasien saat pembayaran online gagal/kedaluwarsa (hasil callback Dupay/PG atau job).
// Dibatalkan sendiri oleh pasien ("ganti metode") tidak dikabarkan.
func notifyPaymentEnded(ctx context.Context, q *db.Queries, inv db.Invoice, pay db.Payment, st db.PaymentStatus) error {
	if !pay.Gateway.Valid {
		return nil // tunai/transfer manual: ditangani kasir
	}
	m := notify.Message{DeepLink: "onelotus://pasien/paket", Data: map[string]any{"invoice_id": inv.ID, "payment_id": pay.ID}}
	switch st {
	case db.PaymentStatusFailed:
		m.Type, m.Title = "payment.failed", "Pembayaran gagal"
		m.Body = fmt.Sprintf("Pembayaran %s gagal dan tidak ada dana yang terpotong. Silakan bayar lagi.", deref(inv.Number))
	case db.PaymentStatusExpired:
		m.Type, m.Title = "payment.expired", "Batas waktu pembayaran habis"
		m.Body = fmt.Sprintf("Kode pembayaran %s sudah kedaluwarsa. Buat pembayaran baru bila ingin melanjutkan.", deref(inv.Number))
	default:
		return nil
	}
	return notify.ToPatient(ctx, q, inv.PatientID, m)
}

// ---- status, batal, verifikasi ----

func (s *Service) Payment(ctx context.Context, id uuid.UUID) (*PayResult, error) {
	p := principal.From(ctx)
	pay, err := s.d.Q.GetPayment(ctx, id)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Pembayaran tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	inv, err := s.d.Q.GetInvoice(ctx, pay.InvoiceID)
	if err != nil {
		return nil, err
	}
	if p.IsPatient() {
		if !s.patientOwns(ctx, p, inv) {
			return nil, apperr.NotFound("Pembayaran tidak ditemukan.")
		}
	} else if err := canSee(p, s.d.Q, ctx, inv); err != nil {
		return nil, err
	}
	// Polling QRIS: bila webhook belum datang tapi QR sudah lewat waktu, tandai kedaluwarsa sekarang.
	if pay.Status == db.PaymentStatusPending && pay.ExpiresAt != nil && s.d.Now().After(*pay.ExpiresAt) {
		_ = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error { return s.endPayment(ctx, q, id, db.PaymentStatusExpired, nil) })
	}
	return s.result(ctx, s.d.Q, id)
}

// patientOwns: diisi modul aplikasi pasien (fase 3).
func (s *Service) patientOwns(ctx context.Context, p *principal.Principal, inv db.Invoice) bool {
	var pid uuid.UUID
	err := s.d.Pool.QueryRow(ctx, `SELECT patient_id FROM patient_accounts WHERE id = $1 AND deleted_at IS NULL`, p.ID).Scan(&pid)
	return err == nil && pid == inv.PatientID
}

func (s *Service) CancelPayment(ctx context.Context, id uuid.UUID) (*PayResult, error) {
	p := principal.From(ctx)
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pay, err := q.GetPaymentForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Pembayaran tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		inv, err := q.GetInvoice(ctx, pay.InvoiceID)
		if err != nil {
			return err
		}
		if err := canSee(p, q, ctx, inv); err != nil {
			return err
		}
		if pay.Status != db.PaymentStatusPending && pay.Status != db.PaymentStatusAwaitingVerification {
			return apperr.Conflict("invalid_transition", "Pembayaran ini tidak menunggu lagi.")
		}
		if err := s.endPayment(ctx, q, id, db.PaymentStatusCancelled, nil); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "cancel_payment", ObjectType: "payment", ObjectID: id.String(),
			PatientID: &inv.PatientID, BranchID: &inv.BranchID})
	})
	if err != nil {
		return nil, err
	}
	return s.result(ctx, s.d.Q, id)
}

func (s *Service) PaymentsToVerify(ctx context.Context, status, method *string) ([]db.ListPaymentsForVerifyRow, error) {
	p := principal.From(ctx)
	if !p.Can(principal.PaymentsVerifyTransfer) {
		return nil, apperr.Forbidden("")
	}
	if status == nil {
		st := "awaiting_verification"
		status = &st
	}
	return s.d.Q.ListPaymentsForVerify(ctx, db.ListPaymentsForVerifyParams{BranchID: p.BranchID, Status: status, Method: method})
}

// Verify: transfer manual disetujui/ditolak oleh staf selain pengunggah (§10).
func (s *Service) Verify(ctx context.Context, id uuid.UUID, approve bool, reason string) (*PayResult, error) {
	p := principal.From(ctx)
	if !p.Can(principal.PaymentsVerifyTransfer) {
		return nil, apperr.Forbidden("")
	}
	reason = strings.TrimSpace(reason)
	if !approve && reason == "" {
		return nil, apperr.Field("reason", "Tulis alasan penolakan.")
	}
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pay, err := q.GetPaymentForUpdate(ctx, id)
		if app.IsNoRows(err) {
			return apperr.NotFound("Pembayaran tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		inv, err := q.GetInvoice(ctx, pay.InvoiceID)
		if err != nil {
			return err
		}
		if !p.InBranch(inv.BranchID) {
			return apperr.NotFound("Pembayaran tidak ditemukan.")
		}
		if pay.Status != db.PaymentStatusAwaitingVerification {
			return apperr.Conflict("invalid_transition", "Transfer ini sudah diverifikasi.")
		}
		if pay.CollectedBy != nil && *pay.CollectedBy == p.ID {
			return apperr.Forbidden("Verifikasi harus oleh staf lain (bukan pengunggah).")
		}
		if approve {
			if _, err := q.SetPaymentStatus(ctx, db.SetPaymentStatusParams{ID: id, Status: db.PaymentStatusAwaitingVerification, VerifiedBy: &p.ID}); err != nil {
				return err
			}
			if err := s.succeed(ctx, q, id); err != nil {
				return err
			}
		} else {
			if _, err := q.SetPaymentStatus(ctx, db.SetPaymentStatusParams{ID: id, Status: db.PaymentStatusRejected, Reason: &reason, VerifiedBy: &p.ID}); err != nil {
				return err
			}
			if err := recompute(ctx, q, inv.ID); err != nil {
				return err
			}
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "verify_transfer", false: "reject_transfer"}[approve],
			ObjectType: "payment", ObjectID: id.String(), PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	return s.result(ctx, s.d.Q, id)
}

// PaymentLink (WB-02): link bayar Tripay sebesar sisa tagihan, dikirim ke WA pasien.
func (s *Service) PaymentLink(ctx context.Context, invoiceID uuid.UUID) (*PayResult, error) {
	inv, err := s.d.Q.GetInvoice(ctx, invoiceID)
	if app.IsNoRows(err) {
		return nil, apperr.NotFound("Tagihan tidak ditemukan.")
	}
	if err != nil {
		return nil, err
	}
	res, err := s.Pay(ctx, invoiceID, PayInput{Method: "payment_link", Amount: inv.Total - inv.PaidAmount, Location: "online"})
	if err != nil {
		return nil, err
	}
	if err := s.queueLink(ctx, s.d.Q, inv.PatientID, invoiceID, res.Payment.PaymentUrl); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) queueLink(ctx context.Context, q *db.Queries, patientID, invoiceID uuid.UUID, url *string) error {
	pt, err := q.GetPatient(ctx, patientID)
	if err != nil {
		return err
	}
	if pt.Phone == nil {
		return apperr.Field("phone", "Pasien belum punya nomor HP.")
	}
	inv, err := q.GetInvoice(ctx, invoiceID)
	if err != nil {
		return err
	}
	vars, _ := json.Marshal(map[string]any{"nama": pt.Name, "link": deref(url), "tagihan": deref(inv.Number), "sisa": inv.Total - inv.PaidAmount})
	return q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: *pt.Phone, TemplateKey: ptr("payment_link"),
		Variables: vars, RelatedType: ptr("invoice"), RelatedID: &invoiceID})
}

// ---- webhook & job ----

// HandleTripay: callback Dupay / Tripay (§10). Tanda tangan diverifikasi dari raw body, status diambil ulang dari API.
func (s *Service) HandleTripay(ctx context.Context, body []byte, signature, event string) error {
	if !s.gw.VerifyCallback(body, signature) {
		return apperr.New(401, "auth_invalid", "Tanda tangan callback tidak valid.")
	}
	if event != "" && event != "payment_status" && event != "dupay" {
		return nil
	}
	var cb struct {
		Reference string `json:"reference"`
		ID        string `json:"id"`
		OrderID   string `json:"order_id"`
	}
	if err := json.Unmarshal(body, &cb); err != nil {
		return apperr.Field("reference", "Format callback tidak valid.")
	}
	ref := cb.Reference
	if ref == "" {
		ref = cb.ID
	}
	if ref == "" && cb.OrderID != "" {
		// Dupay mengirim order_id di payload webhook; cari gateway_ref pembayaran yang sesuai.
		_ = s.d.Pool.QueryRow(ctx,
			`SELECT gateway_ref FROM payments WHERE gateway_ref = $1 OR gateway_payload->>'order_id' = $1 ORDER BY created_at DESC LIMIT 1`,
			cb.OrderID,
		).Scan(&ref)
		if ref == "" {
			ref = cb.OrderID
		}
	}
	if ref == "" {
		return apperr.Field("reference", "Callback tanpa reference/order_id.")
	}
	return s.syncGateway(ctx, ref)
}

func (s *Service) syncGateway(ctx context.Context, reference string) error {
	status, raw, err := s.gw.Status(ctx, reference)
	if err != nil {
		return err
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pay, err := q.GetPaymentByGatewayRef(ctx, db.GetPaymentByGatewayRefParams{
			Gateway: db.NullPaymentGateway{PaymentGateway: db.PaymentGatewayTripay, Valid: true}, GatewayRef: &reference})
		if app.IsNoRows(err) {
			slog.Warn("callback tripay untuk reference tak dikenal", "reference", reference)
			return nil
		}
		if err != nil {
			return err
		}
		if status == gateway.StatusPaid {
			// Nominal di gateway wajib >= nominal pembayaran (fee pelanggan boleh menambah).
			if got, ok := gateway.ReportedAmount(raw); ok && got < pay.Amount {
				slog.Error("nominal gateway kurang dari tagihan", "payment", pay.ID, "reference", reference, "gateway_amount", got, "amount", pay.Amount)
				if err := s.alertCashiers(ctx, q, pay.InvoiceID, "payment.amount_mismatch", "Nominal pembayaran tidak sesuai",
					fmt.Sprintf("Gateway melaporkan Rp%d, seharusnya Rp%d. Cek manual.", got, pay.Amount)); err != nil {
					return err
				}
				if pay.Status == db.PaymentStatusPending {
					reason := fmt.Sprintf("nominal gateway %d < %d", got, pay.Amount)
					if err := s.endPayment(ctx, q, pay.ID, db.PaymentStatusFailed, &reason); err != nil {
						return err
					}
				}
				return app.Audit(ctx, q, app.AuditEntry{Action: "gateway_amount_mismatch", ObjectType: "payment", ObjectID: pay.ID.String(),
					ActorType: "system", Meta: map[string]any{"reference": reference, "gateway_amount": got, "amount": pay.Amount}})
			}
			// Uang masuk untuk pembayaran yang sudah kedaluwarsa/dibatalkan (QR lama, "Ganti metode"):
			// jangan diabaikan — catat sebagai lunas bila tagihan masih kurang, kalau tidak tandai perlu refund.
			if pay.Status == db.PaymentStatusExpired || pay.Status == db.PaymentStatusCancelled || pay.Status == db.PaymentStatusFailed {
				return s.latePaid(ctx, q, pay.ID, pay.InvoiceID, pay.Amount, reference)
			}
		}
		if pay.Status != db.PaymentStatusPending {
			return nil // idempoten
		}
		switch status {
		case gateway.StatusPaid:
			if err := s.succeed(ctx, q, pay.ID); err != nil {
				return err
			}
		case gateway.StatusExpired:
			if err := s.endPayment(ctx, q, pay.ID, db.PaymentStatusExpired, nil); err != nil {
				return err
			}
		case gateway.StatusFailed:
			if err := s.endPayment(ctx, q, pay.ID, db.PaymentStatusFailed, nil); err != nil {
				return err
			}
		default:
			return nil
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "gateway_status", ObjectType: "payment", ObjectID: pay.ID.String(),
			ActorType: "system", Meta: map[string]any{"status": status, "reference": reference}})
	})
}

// latePaid: gateway bilang LUNAS untuk pembayaran yang sudah berakhir di sisi kita.
func (s *Service) latePaid(ctx context.Context, q *db.Queries, payID, invoiceID uuid.UUID, amount int64, reference string) error {
	// Kunci & cek ulang: callback ganda yang datang bersamaan tidak boleh memproses dua kali.
	pay, err := q.GetPaymentForUpdate(ctx, payID)
	if err != nil {
		return err
	}
	if pay.Status != db.PaymentStatusExpired && pay.Status != db.PaymentStatusCancelled && pay.Status != db.PaymentStatusFailed {
		return nil
	}
	inv, err := q.GetInvoiceForUpdate(ctx, invoiceID)
	if err != nil {
		return err
	}
	if inv.Status != db.InvoiceStatusPaid && inv.Total-inv.PaidAmount >= amount {
		if err := s.succeed(ctx, q, payID); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "gateway_late_paid", ObjectType: "payment", ObjectID: payID.String(),
			ActorType: "system", PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"reference": reference}})
	}
	slog.Error("uang masuk untuk tagihan yang sudah lunas, perlu refund", "payment", payID, "invoice", invoiceID, "reference", reference)
	if err := s.alertCashiers(ctx, q, invoiceID, "payment.refund_needed", "Pembayaran ganda — perlu refund",
		fmt.Sprintf("Pasien membayar Rp%d lewat gateway (ref %s) padahal tagihan sudah lunas/berubah. Proses refund.", amount, reference)); err != nil {
		return err
	}
	return app.Audit(ctx, q, app.AuditEntry{Action: "gateway_refund_needed", ObjectType: "payment", ObjectID: payID.String(),
		ActorType: "system", PatientID: &inv.PatientID, BranchID: &inv.BranchID, Meta: map[string]any{"reference": reference, "amount": amount}})
}

func (s *Service) alertCashiers(ctx context.Context, q *db.Queries, invoiceID uuid.UUID, typ, title, body string) error {
	inv, err := q.GetInvoice(ctx, invoiceID)
	if err != nil {
		return err
	}
	cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &inv.BranchID})
	if err != nil {
		return err
	}
	owners, _ := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleOwner, BranchID: &inv.BranchID})
	return notifyStaff(ctx, q, append(cashiers, owners...), typ, title, deref(inv.Number)+": "+body,
		"onelotus://invoices/"+inv.ID.String(), map[string]any{"invoice_id": inv.ID})
}

// ExpirePayments (job tiap menit): QR/VA lewat waktu → expired, tagihan kembali belum bayar.
func (s *Service) ExpirePayments(ctx context.Context) error {
	ids, err := s.d.Q.ExpiredGatewayPayments(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
			pay, err := q.GetPaymentForUpdate(ctx, id)
			if err != nil || pay.Status != db.PaymentStatusPending {
				return err
			}
			return s.endPayment(ctx, q, id, db.PaymentStatusExpired, nil)
		}); err != nil {
			return err
		}
	}
	return nil
}

// RecheckPending (job tiap 2 menit): pembayaran gateway tanpa webhook dicek ulang ke Tripay.
func (s *Service) RecheckPending(ctx context.Context) error {
	if !s.gw.Enabled() {
		return nil
	}
	rows, err := s.d.Q.StalePendingPayments(ctx)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := s.syncGateway(ctx, *r.GatewayRef); err != nil {
			slog.Warn("cek ulang pembayaran gagal", "payment", r.ID, "err", err)
		}
	}
	return nil
}

// GatewayChannels: daftar kanal + biaya dari gateway (kosong bila gateway tidak menyediakannya).
func (s *Service) GatewayChannels(ctx context.Context) ([]gateway.ChannelOption, error) {
	l, ok := s.gw.(gateway.ChannelLister)
	if !ok || !s.gw.Enabled() {
		return nil, nil
	}
	return l.Channels(ctx)
}

// GatewayFee: biaya admin kanal [channel] untuk nominal [amount]; 0 bila daftar kanal tidak tersedia.
func (s *Service) GatewayFee(ctx context.Context, channel string, amount int64) int64 {
	list, err := s.GatewayChannels(ctx)
	if err != nil {
		slog.Warn("daftar kanal gateway gagal dimuat; biaya admin 0", "err", err)
		return 0
	}
	if ch, ok := gateway.FindChannel(list, channel); ok {
		return ch.Fee(amount)
	}
	return 0
}
