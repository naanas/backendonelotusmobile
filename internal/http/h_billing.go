package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/billing"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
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

type invoiceHead struct {
	inv     db.Invoice
	patient *api.PatientListItem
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

func (s *Server) invoiceRowOut(ctx context.Context, r db.ListInvoicesRow) api.Invoice {
	inv := db.Invoice{ID: r.ID, Number: r.Number, BranchID: r.BranchID, PatientID: r.PatientID, SessionID: r.SessionID, Kind: r.Kind,
		Status: r.Status, Subtotal: r.Subtotal, MemberDiscount: r.MemberDiscount, VoucherID: r.VoucherID, VoucherDiscount: r.VoucherDiscount,
		ManualDiscount: r.ManualDiscount, ManualDiscountReason: r.ManualDiscountReason, ManualDiscountStatus: r.ManualDiscountStatus,
		PointsUsed: r.PointsUsed, PointsDiscount: r.PointsDiscount, Total: r.Total, PaidAmount: r.PaidAmount, RefundedAmount: r.RefundedAmount,
		IssuedAt: r.IssuedAt, PaidAt: r.PaidAt, Version: r.Version}
	out := api.Invoice{Id: inv.ID, Number: inv.Number, Kind: api.InvoiceKind(inv.Kind), Status: api.InvoiceStatus(inv.Status),
		IssuedAt: utcPtr(inv.IssuedAt), PaidAt: utcPtr(inv.PaidAt), Version: int(inv.Version), Items: []api.InvoiceItem{}}
	out.Breakdown = breakdown(inv, nil)
	out.Patient = ptr(s.listItem(ctx, listItemSrc{ID: r.PatientID, Number: r.PatientNumber, Name: r.PatientName, BirthDate: r.PatientBirthDate,
		Gender: r.PatientGender, Phone: r.PatientPhone, Archived: r.PatientArchived}))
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

func (s *Server) GetInvoices(ctx context.Context, req api.GetInvoicesRequestObject) (api.GetInvoicesResponseObject, error) {
	pr := req.Params
	in := billing.ListInput{Status: pr.Status, Method: pr.Method, Q: pr.Q, BranchID: pr.BranchId, Cursor: pr.Cursor}
	if pr.Date != nil {
		in.Date = dayPtr(pr.Date)
	}
	in.CollectedBy = pr.CollectedBy
	rows, info, err := s.svc.Billing.List(ctx, in)
	if err != nil {
		return nil, err
	}
	out := make([]api.Invoice, len(rows))
	for i, r := range rows {
		out[i] = s.invoiceRowOut(ctx, r)
	}
	return api.GetInvoices200JSONResponse{Data: out, Page: pageInfo(info)}, nil
}

func (s *Server) PostInvoices(ctx context.Context, req api.PostInvoicesRequestObject) (api.PostInvoicesResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	in := billing.CreateInput{Kind: string(b.Kind), PatientID: b.PatientId, PackageID: b.PackageId}
	if b.StartsOn != nil {
		in.StartsOn = ptr(b.StartsOn.Time)
	}
	for _, it := range deref(b.Items) {
		if it.ServiceId != nil {
			in.Items = append(in.Items, billing.CreateItem{ServiceID: *it.ServiceId, Qty: deref(it.Qty)})
		}
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/invoices", b, func() (api.Invoice, error) {
		d, err := s.svc.Billing.Create(ctx, in)
		if err != nil {
			return api.Invoice{}, err
		}
		return s.invoiceOut(ctx, d), nil
	})
	if err != nil {
		return nil, err
	}
	return api.PostInvoices201JSONResponse{Data: out}, nil
}

func (s *Server) GetInvoicesId(ctx context.Context, req api.GetInvoicesIdRequestObject) (api.GetInvoicesIdResponseObject, error) {
	d, err := s.svc.Billing.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetInvoicesId200JSONResponse{Data: s.invoiceOut(ctx, d)}, nil
}

func (s *Server) PatchInvoicesId(ctx context.Context, req api.PatchInvoicesIdRequestObject) (api.PatchInvoicesIdResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	ver, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	raw := rawBody(ctx)
	in := billing.UpdateInput{}
	if b.Items != nil {
		items := make([]billing.UpdateItem, len(*b.Items))
		var rawItems []struct {
			UnitPrice *int64 `json:"unit_price"`
		}
		_ = json.Unmarshal(raw["items"], &rawItems)
		for i, it := range *b.Items {
			items[i] = billing.UpdateItem{Kind: string(it.Kind), ServiceID: it.ServiceId, Qty: deref(it.Qty), Description: it.Description}
			if i < len(rawItems) {
				items[i].UnitPrice = rawItems[i].UnitPrice
			}
		}
		in.Items = &items
	}
	if _, ok := raw["voucher_code"]; ok {
		in.VoucherCode = &b.VoucherCode
	}
	if _, ok := raw["manual_discount"]; ok {
		var md *billing.ManualDiscount
		if b.ManualDiscount != nil {
			md = &billing.ManualDiscount{Type: string(b.ManualDiscount.Type), Value: int64(b.ManualDiscount.Value), Reason: b.ManualDiscount.Reason}
		}
		in.ManualDiscount = &md
	}
	if _, ok := raw["points_to_use"]; ok {
		in.PointsToUse = &b.PointsToUse
	}
	d, err := s.svc.Billing.Update(ctx, req.Id, in, ver)
	if err != nil {
		return nil, err
	}
	return api.PatchInvoicesId200JSONResponse{Data: s.invoiceOut(ctx, d)}, nil
}

func (s *Server) PostInvoicesIdIssue(ctx context.Context, req api.PostInvoicesIdIssueRequestObject) (api.PostInvoicesIdIssueResponseObject, error) {
	d, err := s.svc.Billing.Issue(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostInvoicesIdIssue200JSONResponse{Data: s.invoiceOut(ctx, d)}, nil
}

func (s *Server) PostInvoicesIdCancel(ctx context.Context, req api.PostInvoicesIdCancelRequestObject) (api.PostInvoicesIdCancelResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	d, err := s.svc.Billing.Cancel(ctx, req.Id, req.Body.Reason)
	if err != nil {
		return nil, err
	}
	return api.PostInvoicesIdCancel200JSONResponse{Data: s.invoiceOut(ctx, d)}, nil
}

func (s *Server) PostInvoicesIdPayments(ctx context.Context, req api.PostInvoicesIdPaymentsRequestObject) (api.PostInvoicesIdPaymentsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	in := billing.PayInput{ID: b.Id, Method: string(b.Method), Amount: b.Amount, CashReceived: b.CashReceived, PackageOwnershipID: b.PackageOwnershipId,
		Points: b.Points, BankName: b.BankName, ProofAttachmentID: b.ProofAttachmentId, OfflineCreatedAt: b.OfflineCreatedAt}
	if b.VaBank != nil {
		in.VaBank = ptr(string(*b.VaBank))
	}
	if b.Ewallet != nil {
		in.Ewallet = ptr(string(*b.Ewallet))
	}
	if b.CollectedAtLocation != nil {
		in.Location = string(*b.CollectedAtLocation)
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/invoices/"+req.Id.String()+"/payments", b,
		func() (api.PaymentResult, error) {
			r, err := s.svc.Billing.Pay(ctx, req.Id, in)
			if err != nil {
				return api.PaymentResult{}, err
			}
			return s.payResult(ctx, r), nil
		})
	if err != nil {
		return nil, err
	}
	return api.PostInvoicesIdPayments201JSONResponse{Data: out}, nil
}

func (s *Server) GetPaymentsId(ctx context.Context, req api.GetPaymentsIdRequestObject) (api.GetPaymentsIdResponseObject, error) {
	r, err := s.svc.Billing.Payment(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetPaymentsId200JSONResponse{Data: s.payResult(ctx, r)}, nil
}

func (s *Server) PostPaymentsIdCancel(ctx context.Context, req api.PostPaymentsIdCancelRequestObject) (api.PostPaymentsIdCancelResponseObject, error) {
	r, err := s.svc.Billing.CancelPayment(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostPaymentsIdCancel200JSONResponse{Data: paymentOut(r.Payment)}, nil
}

func (s *Server) GetPayments(ctx context.Context, req api.GetPaymentsRequestObject) (api.GetPaymentsResponseObject, error) {
	rows, err := s.svc.Billing.PaymentsToVerify(ctx, req.Params.Status, req.Params.Method)
	if err != nil {
		return nil, err
	}
	out := make([]api.Payment, len(rows))
	for i, y := range rows {
		out[i] = paymentOut(db.GetPaymentRow(y))
	}
	return api.GetPayments200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostPaymentsIdVerify(ctx context.Context, req api.PostPaymentsIdVerifyRequestObject) (api.PostPaymentsIdVerifyResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	r, err := s.svc.Billing.Verify(ctx, req.Id, req.Body.Decision == "approve", deref(req.Body.Reason))
	if err != nil {
		return nil, err
	}
	return api.PostPaymentsIdVerify200JSONResponse{Data: s.payResult(ctx, r)}, nil
}

func (s *Server) PostInvoicesIdPaymentLink(ctx context.Context, req api.PostInvoicesIdPaymentLinkRequestObject) (api.PostInvoicesIdPaymentLinkResponseObject, error) {
	r, err := s.svc.Billing.PaymentLink(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostInvoicesIdPaymentLink201JSONResponse{Data: paymentOut(r.Payment)}, nil
}

// ---- struk ----

func (s *Server) GetReceiptsId(ctx context.Context, req api.GetReceiptsIdRequestObject) (api.GetReceiptsIdResponseObject, error) {
	r, err := s.svc.Billing.Receipt(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetReceiptsId200JSONResponse{Data: s.receiptOut(ctx, r)}, nil
}

func (s *Server) PostReceiptsIdSend(ctx context.Context, req api.PostReceiptsIdSendRequestObject) (api.PostReceiptsIdSendResponseObject, error) {
	if err := s.svc.Billing.SendReceipt(ctx, req.Id); err != nil {
		return nil, err
	}
	return api.PostReceiptsIdSend202Response{}, nil
}

func (s *Server) GetReceiptsIdPdf(ctx context.Context, req api.GetReceiptsIdPdfRequestObject) (api.GetReceiptsIdPdfResponseObject, error) {
	url, exp, err := s.svc.Billing.ReceiptPDF(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetReceiptsIdPdf200JSONResponse{Data: api.SignedUrl{Url: url, ExpiresAt: ptr(exp.UTC())}}, nil
}

// ---- refund & piutang ----

func refundOut(r db.Refund) api.Refund {
	out := api.Refund{Id: r.ID, InvoiceId: ptr(r.InvoiceID), Kind: ptr(api.RefundKind(r.Kind)), Amount: r.Amount, Method: ptr(r.Method),
		Status: api.RefundStatus(r.Status), ApprovalId: r.ApprovalID, CreatedAt: ptr(r.CreatedAt.UTC())}
	var imp billing.Impact
	if err := json.Unmarshal(r.Impact, &imp); err == nil {
		out.Impact = &struct {
			CommissionDelta         *int64 `json:"commission_delta,omitempty"`
			PackageSessionsReturned *int   `json:"package_sessions_returned,omitempty"`
			PointsReturned          *int   `json:"points_returned,omitempty"`
			PointsRevoked           *int   `json:"points_revoked,omitempty"`
		}{CommissionDelta: ptr(imp.CommissionDelta), PackageSessionsReturned: ptr(imp.PackageSessionsReturned),
			PointsReturned: ptr(imp.PointsReturned), PointsRevoked: ptr(imp.PointsRevoked)}
	}
	return out
}

func (s *Server) PostInvoicesIdRefunds(ctx context.Context, req api.PostInvoicesIdRefundsRequestObject) (api.PostInvoicesIdRefundsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	r, err := s.svc.Billing.Refund(ctx, req.Id, billing.RefundInput{Kind: string(b.Kind), Amount: b.Amount, ReasonCode: b.ReasonCode,
		Note: b.Note, Method: string(b.Method), ProofAttachmentID: b.ProofAttachmentId})
	if err != nil {
		return nil, err
	}
	return api.PostInvoicesIdRefunds201JSONResponse{Data: refundOut(r)}, nil
}

func (s *Server) GetRefunds(ctx context.Context, req api.GetRefundsRequestObject) (api.GetRefundsResponseObject, error) {
	rows, err := s.svc.Billing.Refunds(ctx, req.Params.Status, dayPtr(req.Params.From), dayPtr(req.Params.To))
	if err != nil {
		return nil, err
	}
	out := make([]api.Refund, len(rows))
	for i, r := range rows {
		out[i] = refundOut(r)
	}
	return api.GetRefunds200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) GetReceivables(ctx context.Context, req api.GetReceivablesRequestObject) (api.GetReceivablesResponseObject, error) {
	rows, info, err := s.svc.Billing.Receivables(ctx, deref(req.Params.MinAgeDays), req.Params.Cursor, nil)
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	out := make([]api.Receivable, len(rows))
	for i, r := range rows {
		since := r.CreatedAt
		if r.IssuedAt != nil {
			since = *r.IssuedAt
		}
		out[i] = api.Receivable{InvoiceId: r.ID, Balance: deref(r.Balance), AgeDays: int(now.Sub(since).Hours() / 24),
			LastRemindedAt: epochNil(r.LastRemindedAt),
			Patient: ptr(s.listItem(ctx, listItemSrc{ID: r.PatientID, Number: r.PatientNumber, Name: r.PatientName, BirthDate: r.PatientBirthDate,
				Gender: r.PatientGender, Phone: r.PatientPhone}))}
	}
	return api.GetReceivables200JSONResponse{Data: out, Page: pageInfo(info)}, nil
}

func (s *Server) PostReceivablesRemind(ctx context.Context, req api.PostReceivablesRemindRequestObject) (api.PostReceivablesRemindResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	if _, err := s.svc.Billing.Remind(ctx, req.Body.InvoiceIds, req.Body.TemplateKey); err != nil {
		return nil, err
	}
	return api.PostReceivablesRemind202Response{}, nil
}

func (s *Server) GetVouchersValidate(ctx context.Context, req api.GetVouchersValidateRequestObject) (api.GetVouchersValidateResponseObject, error) {
	if req.Params.Code == nil || req.Params.InvoiceId == nil {
		return nil, apperr.Field("code", "Isi kode voucher.")
	}
	id := *req.Params.InvoiceId
	ok, d, reason, err := s.svc.Billing.ValidateVoucher(ctx, *req.Params.Code, id)
	if err != nil {
		return nil, err
	}
	var out api.GetVouchersValidate200JSONResponse
	out.Data.Valid, out.Data.Discount = ok, d
	if reason != "" {
		out.Data.Reason = &reason
	}
	return out, nil
}

// ---- paket & poin pasien ----

func ownershipOut(x db.ListPatientPackagesRow) api.PackageOwnership {
	return api.PackageOwnership{Id: x.ID, Remaining: int(x.SessionsTotal - x.SessionsUsed), SessionsTotal: ptr(int(x.SessionsTotal)),
		SessionsUsed: ptr(int(x.SessionsUsed)), StartsOn: datePtr(&x.StartsOn), ExpiresOn: datePtr(&x.ExpiresOn), Status: api.PackageOwnershipStatus(x.Status),
		Package: &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: ptr(x.PackageID), Name: ptr(x.PackageName)}}
}

func (s *Server) GetPatientsIdPackages(ctx context.Context, req api.GetPatientsIdPackagesRequestObject) (api.GetPatientsIdPackagesResponseObject, error) {
	rows, err := s.svc.Billing.PatientPackages(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	out := make([]api.PackageOwnership, len(rows))
	for i, x := range rows {
		out[i] = ownershipOut(x)
	}
	return api.GetPatientsIdPackages200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func pointsOut(p *billing.PointsSummary) api.PointsSummary {
	out := api.PointsSummary{Balance: int(p.Balance), ValueRupiah: ptr(p.ValueRupiah), ReferralCode: p.ReferralCode, ReferralsRewarded: ptr(p.ReferralCount)}
	exp := make([]struct {
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
		Points    *int       `json:"points,omitempty"`
	}, len(p.Expiring))
	for i, e := range p.Expiring {
		exp[i].ExpiresAt, exp[i].Points = utcPtr(e.ExpiresAt), ptr(int(e.Delta))
	}
	out.Expiring = &exp
	hist := make([]struct {
		At     *time.Time `json:"at,omitempty"`
		Delta  *int       `json:"delta,omitempty"`
		Reason *string    `json:"reason,omitempty"`
	}, len(p.History))
	for i, h := range p.History {
		hist[i].At, hist[i].Delta, hist[i].Reason = ptr(h.CreatedAt.UTC()), ptr(int(h.Delta)), ptr(string(h.Reason))
	}
	out.History = &hist
	return out
}

func (s *Server) GetPatientsIdPoints(ctx context.Context, req api.GetPatientsIdPointsRequestObject) (api.GetPatientsIdPointsResponseObject, error) {
	p, err := s.svc.Billing.PatientPoints(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetPatientsIdPoints200JSONResponse{Data: pointsOut(p)}, nil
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

// GET /v1/events (SSE): payment.updated, session.updated, booking.new untuk cabang aktif;
// token pasien hanya event miliknya. Klien tetap polling bila SSE putus.
func (s *Server) events(w nethttp.ResponseWriter, r *nethttp.Request) {
	p := principal.From(r.Context())
	if p == nil {
		apperr.Write(w, r, apperr.ErrAuthExpired)
		return
	}
	fl, ok := w.(nethttp.Flusher)
	if !ok {
		apperr.Write(w, r, apperr.New(500, "server_error", "Streaming tidak didukung."))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, stop := s.Bus.Subscribe()
	defer stop()
	var patientID *uuid.UUID
	if p.IsPatient() {
		var pid uuid.UUID
		if err := s.d.Pool.QueryRow(r.Context(), `SELECT patient_id FROM patient_accounts WHERE id = $1`, p.ID).Scan(&pid); err == nil {
			patientID = &pid
		}
	}
	fmt.Fprint(w, ": ok\n\n")
	fl.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case e := <-ch:
			if p.IsPatient() {
				if patientID == nil || e.SubjectID == nil || *e.SubjectID != *patientID {
					continue
				}
			} else if e.BranchID != p.BranchID {
				continue
			}
			data, _ := json.Marshal(e.Data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data)
			fl.Flush()
		}
	}
}

// GET /v1/sessions/{id}/invoice (tambahan): {"data": Invoice|null}.
func (s *Server) sessionInvoice(w nethttp.ResponseWriter, r *nethttp.Request) {
	ctx := r.Context()
	if p := principal.From(ctx); !p.IsStaff() {
		apperr.Write(w, r, apperr.ErrAuthExpired)
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		apperr.Write(w, r, apperr.NotFound("Sesi tidak ditemukan."))
		return
	}
	var data any
	d, err := s.svc.Billing.BySession(ctx, id)
	switch e := err.(type) {
	case nil:
		data = s.invoiceOut(ctx, d)
	case *apperr.Error:
		if e.Code != "not_found" {
			apperr.Write(w, r, err)
			return
		}
	default:
		apperr.Write(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

// GET /v1/payments/{id}/proof (tambahan): {"data": {"url", "expires_at"}} foto bukti transfer manual.
func (s *Server) paymentProof(w nethttp.ResponseWriter, r *nethttp.Request) {
	ctx := r.Context()
	if p := principal.From(ctx); !p.Can(principal.PaymentsVerifyTransfer) {
		apperr.Write(w, r, apperr.Forbidden(""))
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		apperr.Write(w, r, apperr.NotFound("Pembayaran tidak ditemukan."))
		return
	}
	pay, err := s.d.Q.GetPayment(ctx, id)
	if err != nil || pay.ProofAttachmentID == nil {
		apperr.Write(w, r, apperr.NotFound("Bukti transfer tidak ditemukan."))
		return
	}
	url, exp, err := s.svc.Uploads.URL(ctx, *pay.ProofAttachmentID)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"url": url, "expires_at": exp.UTC()}})
}
