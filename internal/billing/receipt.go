package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/pdf"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// ReceiptItem/Snapshot: isi struk §6.4.5 saat terbit (tanpa catatan medis), disimpan apa adanya.
type ReceiptItem struct {
	ID          uuid.UUID  `json:"id"`
	Kind        string     `json:"kind"`
	ServiceID   *uuid.UUID `json:"service_id"`
	PackageID   *uuid.UUID `json:"package_id"`
	Description string     `json:"description"`
	Qty         int32      `json:"qty"`
	UnitPrice   int64      `json:"unit_price"`
	Amount      int64      `json:"amount"`
}

type ReceiptPayment struct {
	Method string  `json:"method"`
	Amount int64   `json:"amount"`
	Ref    *string `json:"ref"`
}

type Snapshot struct {
	Branch struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"branch"`
	Patient struct {
		Name   string `json:"name"`
		Number int32  `json:"number"`
	} `json:"patient"`
	InvoiceNumber    string           `json:"invoice_number"`
	TherapistName    *string          `json:"therapist_name"`
	Items            []ReceiptItem    `json:"items"`
	Breakdown        map[string]any   `json:"breakdown"`
	Payments         []ReceiptPayment `json:"payments"`
	ChangeGiven      *int64           `json:"change_given"`
	PackageRemaining *int32           `json:"package_remaining"`
	PointsEarned     int32            `json:"points_earned"`
	CollectedBy      string           `json:"collected_by"`
}

func (s *Service) createReceipt(ctx context.Context, q *db.Queries, inv db.Invoice, pays []db.ListInvoicePaymentsRow, earned int32) (db.Receipt, error) {
	if r, err := q.GetReceiptByInvoice(ctx, inv.ID); err == nil {
		return r, nil
	}
	br, err := q.GetBranch(ctx, inv.BranchID)
	if err != nil {
		return db.Receipt{}, err
	}
	pt, err := q.GetPatient(ctx, inv.PatientID)
	if err != nil {
		return db.Receipt{}, err
	}
	items, err := q.ListInvoiceItems(ctx, inv.ID)
	if err != nil {
		return db.Receipt{}, err
	}
	var snap Snapshot
	snap.Branch.Name, snap.Branch.Address = br.Name, br.Address
	snap.Patient.Name, snap.Patient.Number = pt.Name, deref(pt.Number)
	snap.InvoiceNumber = deref(inv.Number)
	snap.PointsEarned = earned
	if inv.SessionID != nil {
		if v, err := q.GetSessionView(ctx, *inv.SessionID); err == nil {
			snap.TherapistName = v.TherapistName
		}
	}
	for _, it := range items {
		snap.Items = append(snap.Items, ReceiptItem{ID: it.ID, Kind: string(it.Kind), ServiceID: it.ServiceID, PackageID: it.PackageID,
			Description: it.Description, Qty: it.Qty, UnitPrice: it.UnitPrice, Amount: it.Amount})
	}
	code := ""
	if inv.VoucherID != nil {
		code, _ = q.VoucherCode(ctx, *inv.VoucherID)
	}
	snap.Breakdown = map[string]any{"subtotal": inv.Subtotal, "member_discount": inv.MemberDiscount, "voucher_code": code,
		"voucher_discount": inv.VoucherDiscount, "manual_discount": inv.ManualDiscount, "points_used": inv.PointsUsed,
		"points_discount": inv.PointsDiscount, "total": inv.Total, "paid": inv.PaidAmount}
	var collectors []string
	for _, y := range pays {
		if y.Status != db.PaymentStatusSucceeded {
			continue
		}
		ref := y.GatewayRef
		if y.Method == db.PaymentMethodTransferManual {
			ref = y.BankName
		}
		snap.Payments = append(snap.Payments, ReceiptPayment{Method: string(y.Method), Amount: y.Amount, Ref: ref})
		if y.ChangeGiven != nil {
			snap.ChangeGiven = y.ChangeGiven
		}
		if y.PackageOwnershipID != nil {
			if po, err := q.GetOwnershipForUpdate(ctx, *y.PackageOwnershipID); err == nil {
				rem := po.SessionsTotal - po.SessionsUsed
				snap.PackageRemaining = &rem
			}
		}
		if y.CollectorName != nil && !strings.Contains(strings.Join(collectors, ","), *y.CollectorName) {
			collectors = append(collectors, *y.CollectorName)
		}
	}
	snap.CollectedBy = strings.Join(collectors, ", ")
	raw, err := json.Marshal(snap)
	if err != nil {
		return db.Receipt{}, err
	}
	n, err := q.NextReceiptNumber(ctx, inv.BranchID)
	if err != nil {
		return db.Receipt{}, err
	}
	return q.CreateReceipt(ctx, db.CreateReceiptParams{InvoiceID: inv.ID, BranchID: inv.BranchID,
		Number: fmt.Sprintf("STR-%s-%05d", br.Code, n), Snapshot: raw})
}

func (s *Service) receipt(ctx context.Context, id uuid.UUID) (db.Receipt, db.Invoice, error) {
	p := principal.From(ctx)
	r, err := s.d.Q.GetReceipt(ctx, id)
	if app.IsNoRows(err) {
		return r, db.Invoice{}, apperr.NotFound("Struk tidak ditemukan.")
	}
	if err != nil {
		return r, db.Invoice{}, err
	}
	inv, err := s.d.Q.GetInvoice(ctx, r.InvoiceID)
	if err != nil {
		return r, inv, err
	}
	if p.IsPatient() {
		if !s.patientOwns(ctx, p, inv) {
			return r, inv, apperr.NotFound("Struk tidak ditemukan.")
		}
		return r, inv, nil
	}
	return r, inv, canSee(p, s.d.Q, ctx, inv)
}

func (s *Service) Receipt(ctx context.Context, id uuid.UUID) (db.Receipt, error) {
	r, _, err := s.receipt(ctx, id)
	return r, err
}

// SendReceipt: antre WA struk ke pasien (dikirim worker outbox).
func (s *Service) SendReceipt(ctx context.Context, id uuid.UUID) error {
	r, inv, err := s.receipt(ctx, id)
	if err != nil {
		return err
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pt, err := q.GetPatient(ctx, inv.PatientID)
		if err != nil {
			return err
		}
		if pt.Phone == nil {
			return apperr.Field("phone", "Pasien belum punya nomor HP.")
		}
		var snap Snapshot
		_ = json.Unmarshal(r.Snapshot, &snap)
		vars, _ := json.Marshal(map[string]any{"nama": pt.Name, "struk": r.Number, "total": snap.Breakdown["total"], "cabang": snap.Branch.Name})
		if err := q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: *pt.Phone, TemplateKey: ptr("receipt"),
			Variables: vars, RelatedType: ptr("receipt"), RelatedID: &r.ID}); err != nil {
			return err
		}
		if err := q.MarkReceiptSent(ctx, r.ID); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "send_receipt", ObjectType: "receipt", ObjectID: r.ID.String(),
			PatientID: &inv.PatientID, BranchID: &inv.BranchID})
	})
}

func rupiah(v any) string {
	var n int64
	switch x := v.(type) {
	case int64:
		n = x
	case float64:
		n = int64(x)
	case int32:
		n = int64(x)
	case int:
		n = int64(x)
	}
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-Rp" + b.String()
	}
	return "Rp" + b.String()
}

// ReceiptPDF: buat (sekali) PDF struk di bucket documents lalu signed URL 5 menit.
func (s *Service) ReceiptPDF(ctx context.Context, id uuid.UUID) (string, time.Time, error) {
	r, _, err := s.receipt(ctx, id)
	if err != nil {
		return "", time.Time{}, err
	}
	object := "receipts/" + r.ID.String() + ".pdf"
	if r.PdfPath == nil {
		var snap Snapshot
		_ = json.Unmarshal(r.Snapshot, &snap)
		doc := pdf.New(300, 640)
		doc.Margin = 18
		doc.Add(pdf.Line{Text: snap.Branch.Name, Bold: true, Size: 12}, pdf.Line{Text: snap.Branch.Address, Size: 8},
			pdf.Line{Text: ""}, pdf.Line{Text: "Struk " + r.Number, Bold: true},
			pdf.Line{Text: r.IssuedAt.In(Jakarta).Format("02/01/2006 15:04") + " WIB", Size: 8},
			pdf.Line{Text: fmt.Sprintf("Pasien: %s (#%04d)", snap.Patient.Name, snap.Patient.Number), Size: 9})
		if snap.TherapistName != nil {
			doc.Add(pdf.Line{Text: "Terapis: " + *snap.TherapistName, Size: 9})
		}
		doc.Add(pdf.Line{Text: ""})
		for _, it := range snap.Items {
			doc.Add(pdf.Line{Text: fmt.Sprintf("%s  %dx %s = %s", it.Description, it.Qty, rupiah(it.UnitPrice), rupiah(it.Amount)), Size: 9})
		}
		doc.Add(pdf.Line{Text: ""})
		for _, k := range []struct{ key, label string }{{"subtotal", "Subtotal"}, {"member_discount", "Harga member"},
			{"voucher_discount", "Voucher"}, {"manual_discount", "Diskon"}, {"points_discount", "Poin"}, {"total", "Total"}} {
			if v, ok := snap.Breakdown[k.key].(float64); ok && (v != 0 || k.key == "total") {
				doc.Add(pdf.Line{Text: k.label + ": " + rupiah(v), Size: 9, Bold: k.key == "total"})
			}
		}
		for _, y := range snap.Payments {
			doc.Add(pdf.Line{Text: "Bayar " + y.Method + ": " + rupiah(y.Amount), Size: 9})
		}
		if snap.ChangeGiven != nil && *snap.ChangeGiven > 0 {
			doc.Add(pdf.Line{Text: "Kembali: " + rupiah(*snap.ChangeGiven), Size: 9})
		}
		if snap.PackageRemaining != nil {
			doc.Add(pdf.Line{Text: fmt.Sprintf("Sisa paket: %d sesi", *snap.PackageRemaining), Size: 9})
		}
		if snap.PointsEarned > 0 {
			doc.Add(pdf.Line{Text: fmt.Sprintf("Poin didapat: %d", snap.PointsEarned), Size: 9})
		}
		doc.Add(pdf.Line{Text: ""}, pdf.Line{Text: "Kasir: " + snap.CollectedBy, Size: 8}, pdf.Line{Text: "Terima kasih.", Size: 9})
		if err := s.st.Upload(ctx, "documents", object, "application/pdf", doc.Bytes()); err != nil {
			return "", time.Time{}, err
		}
		path := "documents/" + object
		if err := s.d.Q.SetReceiptPDF(ctx, db.SetReceiptPDFParams{ID: r.ID, PdfPath: &path}); err != nil {
			return "", time.Time{}, err
		}
	}
	url, err := s.st.SignDownload(ctx, "documents", object, 5*time.Minute)
	return url, s.d.Now().Add(5 * time.Minute), err
}
