package http

import (
	"context"
	"encoding/json"
	"io"
	nethttp "net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/billing"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
)

// ---- serializer ----

func paymentOut(y db.GetPaymentRow) api.Payment {
	out := api.Payment{Id: y.ID, InvoiceId: ptr(y.InvoiceID), Method: api.PaymentMethod(y.Method), Amount: y.Amount,
		Status: api.PaymentStatus(y.Status), CashReceived: y.CashReceived, ChangeGiven: y.ChangeGiven, QrString: y.QrString,
		VaBank: y.VaBank, VaNumber: y.VaNumber, PaymentUrl: y.PaymentUrl, ExpiresAt: utcPtr(y.ExpiresAt), GatewayRef: y.GatewayRef,
		PaidAt: utcPtr(y.PaidAt), CreatedAt: ptr(y.CreatedAt.UTC())}
	if y.CollectedBy != nil {
		out.CollectedBy = &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: y.CollectedBy, Name: y.CollectorName}
	}
	return out
}

func listPaymentOut(y db.ListInvoicePaymentsRow) api.Payment { return paymentOut(db.GetPaymentRow(y)) }

func invoiceItemOut(it db.InvoiceItem) api.InvoiceItem {
	return api.InvoiceItem{Id: ptr(it.ID), Kind: api.InvoiceItemKind(it.Kind), ServiceId: it.ServiceID, PackageId: it.PackageID,
		Description: it.Description, Qty: int(it.Qty), UnitPrice: it.UnitPrice, Amount: it.Amount}
}

func breakdown(inv db.Invoice, code *string) struct {
	Balance              *int64                                    `json:"balance,omitempty"`
	ManualDiscount       *int64                                    `json:"manual_discount,omitempty"`
	ManualDiscountStatus *api.InvoiceBreakdownManualDiscountStatus `json:"manual_discount_status,omitempty"`
	MemberDiscount       *int64                                    `json:"member_discount,omitempty"`
	Paid                 *int64                                    `json:"paid,omitempty"`
	PointsDiscount       *int64                                    `json:"points_discount,omitempty"`
	PointsUsed           *int                                      `json:"points_used,omitempty"`
	Refunded             *int64                                    `json:"refunded,omitempty"`
	Subtotal             *int64                                    `json:"subtotal,omitempty"`
	Total                *int64                                    `json:"total,omitempty"`
	VoucherCode          *string                                   `json:"voucher_code"`
	VoucherDiscount      *int64                                    `json:"voucher_discount,omitempty"`
} {
	var b struct {
		Balance              *int64                                    `json:"balance,omitempty"`
		ManualDiscount       *int64                                    `json:"manual_discount,omitempty"`
		ManualDiscountStatus *api.InvoiceBreakdownManualDiscountStatus `json:"manual_discount_status,omitempty"`
		MemberDiscount       *int64                                    `json:"member_discount,omitempty"`
		Paid                 *int64                                    `json:"paid,omitempty"`
		PointsDiscount       *int64                                    `json:"points_discount,omitempty"`
		PointsUsed           *int                                      `json:"points_used,omitempty"`
		Refunded             *int64                                    `json:"refunded,omitempty"`
		Subtotal             *int64                                    `json:"subtotal,omitempty"`
		Total                *int64                                    `json:"total,omitempty"`
		VoucherCode          *string                                   `json:"voucher_code"`
		VoucherDiscount      *int64                                    `json:"voucher_discount,omitempty"`
	}
	st := "none"
	if inv.ManualDiscountStatus != nil {
		st = *inv.ManualDiscountStatus
	}
	bal := inv.Total - inv.PaidAmount
	if bal < 0 || inv.Status == db.InvoiceStatusCancelled {
		bal = 0
	}
	b.Subtotal, b.MemberDiscount, b.VoucherDiscount, b.ManualDiscount = ptr(inv.Subtotal), ptr(inv.MemberDiscount), ptr(inv.VoucherDiscount), ptr(inv.ManualDiscount)
	b.ManualDiscountStatus = ptr(api.InvoiceBreakdownManualDiscountStatus(st))
	b.PointsUsed, b.PointsDiscount, b.Total = ptr(int(inv.PointsUsed)), ptr(inv.PointsDiscount), ptr(inv.Total)
	b.Paid, b.Refunded, b.Balance, b.VoucherCode = ptr(inv.PaidAmount), ptr(inv.RefundedAmount), ptr(bal), code
	return b
}

func (s *Server) invoiceOut(ctx context.Context, d *billing.Detail) api.Invoice {
	inv := d.Invoice
	out := api.Invoice{Id: inv.ID, Number: inv.Number, Kind: api.InvoiceKind(inv.Kind), Status: api.InvoiceStatus(inv.Status),
		IssuedAt: utcPtr(inv.IssuedAt), PaidAt: utcPtr(inv.PaidAt), Version: int(inv.Version), Items: []api.InvoiceItem{}}
	out.Breakdown = breakdown(inv, d.VoucherCode)
	pt := d.Patient
	out.Patient = ptr(s.listItem(ctx, listItemSrc{ID: pt.ID, Number: pt.Number, Name: pt.Name, BirthDate: pt.BirthDate, Gender: pt.Gender,
		Phone: pt.Phone, Archived: pt.IsArchived}))
	for _, it := range d.Items {
		out.Items = append(out.Items, invoiceItemOut(it))
	}
	pays := make([]api.Payment, 0, len(d.Payments))
	for _, y := range d.Payments {
		pays = append(pays, listPaymentOut(y))
	}
	out.Payments = &pays
	if d.Session != nil {
		out.Session = &struct {
			Date          *time.Time          `json:"date,omitempty"`
			Id            *openapi_types.UUID `json:"id,omitempty"`
			TherapistName *string             `json:"therapist_name,omitempty"`
		}{Date: ptr(d.Session.Session.ScheduledStart.UTC()), Id: ptr(d.Session.Session.ID), TherapistName: d.Session.TherapistName}
	}
	if d.Receipt != nil {
		out.ReceiptId = ptr(d.Receipt.ID)
	}
	return out
}

func (s *Server) receiptOut(ctx context.Context, r db.Receipt) api.Receipt {
	var snap billing.Snapshot
	_ = json.Unmarshal(r.Snapshot, &snap)
	out := api.Receipt{Id: r.ID, Number: r.Number, IssuedAt: r.IssuedAt.UTC(), LastSentAt: utcPtr(r.LastSentAt),
		TherapistName: snap.TherapistName, ChangeGiven: snap.ChangeGiven, PointsEarned: ptr(int(snap.PointsEarned)), CollectedBy: ptr(snap.CollectedBy),
		Breakdown: &snap.Breakdown}
	out.Branch = &struct {
		Address *string `json:"address,omitempty"`
		Name    *string `json:"name,omitempty"`
	}{Address: ptr(snap.Branch.Address), Name: ptr(snap.Branch.Name)}
	out.Patient = &struct {
		Name   *string `json:"name,omitempty"`
		Number *int    `json:"number,omitempty"`
	}{Name: ptr(snap.Patient.Name), Number: ptr(int(snap.Patient.Number))}
	if snap.PackageRemaining != nil {
		out.PackageRemaining = ptr(int(*snap.PackageRemaining))
	}
	items := make([]api.InvoiceItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, api.InvoiceItem{Id: ptr(it.ID), Kind: api.InvoiceItemKind(it.Kind), ServiceId: it.ServiceID, PackageId: it.PackageID,
			Description: it.Description, Qty: int(it.Qty), UnitPrice: it.UnitPrice, Amount: it.Amount})
	}
	out.Items = &items
	pays := make([]struct {
		Amount *int64  `json:"amount,omitempty"`
		Method *string `json:"method,omitempty"`
		Ref    *string `json:"ref"`
	}, len(snap.Payments))
	for i, y := range snap.Payments {
		pays[i].Amount, pays[i].Method, pays[i].Ref = ptr(y.Amount), ptr(y.Method), y.Ref
	}
	out.Payments = &pays
	return out
}

func (s *Server) payResult(ctx context.Context, r *billing.PayResult) api.PaymentResult {
	out := api.PaymentResult{Payment: paymentOut(r.Payment), Invoice: s.invoiceOut(ctx, r.Invoice)}
	if r.Receipt != nil {
		out.Receipt = ptr(s.receiptOut(ctx, *r.Receipt))
	}
	return out
}

// ---- tagihan ----

// ---- struk ----

func (s *Server) GetReceiptsId(ctx context.Context, req api.GetReceiptsIdRequestObject) (api.GetReceiptsIdResponseObject, error) {
	r, err := s.svc.Billing.Receipt(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetReceiptsId200JSONResponse{Data: s.receiptOut(ctx, r)}, nil
}

func (s *Server) GetReceiptsIdPdf(ctx context.Context, req api.GetReceiptsIdPdfRequestObject) (api.GetReceiptsIdPdfResponseObject, error) {
	url, exp, err := s.svc.Billing.ReceiptPDF(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetReceiptsIdPdf200JSONResponse{Data: api.SignedUrl{Url: url, ExpiresAt: ptr(exp.UTC())}}, nil
}

// ---- refund & piutang ----

// ---- paket & poin pasien ----

func ownershipOut(x db.ListPatientPackagesRow) api.PackageOwnership {
	return api.PackageOwnership{Id: x.ID, Remaining: int(x.SessionsTotal - x.SessionsUsed), SessionsTotal: ptr(int(x.SessionsTotal)),
		SessionsUsed: ptr(int(x.SessionsUsed)), StartsOn: datePtr(&x.StartsOn), ExpiresOn: datePtr(&x.ExpiresOn), Status: api.PackageOwnershipStatus(x.Status),
		Package: &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: ptr(x.PackageID), Name: ptr(x.PackageName)}}
}

// ---- webhook & event ----

type rawReqKey struct{}

type rawReq struct {
	body    []byte
	headers nethttp.Header
}

// keepWebhookBody: callback gateway diverifikasi dari raw body (§10), jadi body & header disimpan di context.
func keepWebhookBody(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if r.Method == nethttp.MethodPost && len(r.URL.Path) > len("/v1/webhooks/") && r.URL.Path[:len("/v1/webhooks/")] == "/v1/webhooks/" {
			b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err == nil {
				r = r.WithContext(context.WithValue(r.Context(), rawReqKey{}, rawReq{body: b, headers: r.Header.Clone()}))
				r.Body = io.NopCloser(bytesReader(b))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) PostWebhooksPaymentsTripay(ctx context.Context, _ api.PostWebhooksPaymentsTripayRequestObject) (api.PostWebhooksPaymentsTripayResponseObject, error) {
	raw, _ := ctx.Value(rawReqKey{}).(rawReq)
	sig := raw.headers.Get("X-Dupay-Signature")
	event := "dupay"
	if sig == "" {
		sig = raw.headers.Get("X-Callback-Signature")
		event = raw.headers.Get("X-Callback-Event")
	}
	if err := s.svc.Billing.HandleTripay(ctx, raw.body, sig, event); err != nil {
		return nil, err
	}
	// Dupay & Tripay mengharapkan {"success": true}; data.ok untuk konsistensi kontrak.
	return tripayAck{}, nil
}

// webhookDupay: endpoint alias POST /v1/webhooks/payments/dupay untuk callback dari Dupay.
func (s *Server) webhookDupay(w nethttp.ResponseWriter, r *nethttp.Request) {
	raw, _ := r.Context().Value(rawReqKey{}).(rawReq)
	sig := raw.headers.Get("X-Dupay-Signature")
	if sig == "" {
		sig = raw.headers.Get("X-Callback-Signature")
	}
	if err := s.svc.Billing.HandleTripay(r.Context(), raw.body, sig, "dupay"); err != nil {
		apperr.Write(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"success":true,"data":{"ok":true}}`))
}

type tripayAck struct{}

func (tripayAck) VisitPostWebhooksPaymentsTripayResponse(w nethttp.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	_, err := w.Write([]byte(`{"success":true,"data":{"ok":true}}`))
	return err
}

// Status kirim WhatsApp: penyedia belum dipilih (§18 no. 7). Bentuk umum {provider_ref|id, status, error}.
func (s *Server) PostWebhooksWhatsapp(ctx context.Context, req api.PostWebhooksWhatsappRequestObject) (api.PostWebhooksWhatsappResponseObject, error) {
	raw, _ := ctx.Value(rawReqKey{}).(rawReq)
	if s.WhatsAppWebhookSecret == "" || raw.headers.Get("X-Webhook-Secret") != s.WhatsAppWebhookSecret {
		return nil, apperr.New(401, "auth_invalid", "Secret webhook tidak valid.")
	}
	var body struct {
		ProviderRef string `json:"provider_ref"`
		ID          string `json:"id"`
		Status      string `json:"status"`
		Error       string `json:"error"`
	}
	_ = json.Unmarshal(raw.body, &body)
	ref := body.ProviderRef
	if ref == "" {
		ref = body.ID
	}
	st := map[string]db.OutboxStatus{"sent": db.OutboxStatusSent, "delivered": db.OutboxStatusSent, "read": db.OutboxStatusSent,
		"failed": db.OutboxStatusFailed}[body.Status]
	if ref != "" && st != "" {
		var e *string
		if body.Error != "" {
			e = &body.Error
		}
		if err := s.d.Q.OutboxByProviderRef(ctx, db.OutboxByProviderRefParams{ProviderRef: &ref, Status: st, LastError: e}); err != nil {
			return nil, err
		}
	}
	return api.PostWebhooksWhatsapp200JSONResponse{Data: api.WebhookAck{Ok: ptr(true)}}, nil
}
