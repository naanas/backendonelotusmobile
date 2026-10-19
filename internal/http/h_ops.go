package http

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/cash"
	"github.com/onelotuspt/api/internal/commissions"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/reports"
	"github.com/onelotuspt/api/internal/settings"
)

func idName(id uuid.UUID, name string) *struct {
	Id   *openapi_types.UUID `json:"id,omitempty"`
	Name *string             `json:"name,omitempty"`
} {
	return &struct {
		Id   *openapi_types.UUID `json:"id,omitempty"`
		Name *string             `json:"name,omitempty"`
	}{Id: &id, Name: &name}
}

// ---- kas ----

func handoverOut(h db.CashHandover, name string) api.CashHandover {
	return api.CashHandover{Id: h.ID, BusinessDate: datePtr(&h.BusinessDate), AmountExpected: h.AmountExpected, AmountReceived: h.AmountReceived,
		Status: api.CashHandoverStatus(h.Status), CashierId: h.CashierID, Note: h.Note, Therapist: idName(h.TherapistID, name)}
}

func (s *Server) GetMeCash(ctx context.Context, _ api.GetMeCashRequestObject) (api.GetMeCashResponseObject, error) {
	rows, err := s.svc.Cash.Mine(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.CashCarried, len(rows))
	for i, c := range rows {
		out[i] = api.CashCarried{Date: dateOf(&c.Date), Total: c.Total, Status: api.CashCarriedStatus(c.Status), HandoverId: c.HandoverID}
		tx := make([]struct {
			Amount      *int64              `json:"amount,omitempty"`
			At          *time.Time          `json:"at,omitempty"`
			PatientName *string             `json:"patient_name,omitempty"`
			PaymentId   *openapi_types.UUID `json:"payment_id,omitempty"`
		}, len(c.Transactions))
		for j, t := range c.Transactions {
			tx[j].Amount, tx[j].At, tx[j].PatientName, tx[j].PaymentId = ptr(t.Amount), utcPtr(t.PaidAt), ptr(t.PatientName), ptr(t.ID)
		}
		out[i].Transactions = &tx
	}
	return api.GetMeCash200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostCashHandovers(ctx context.Context, req api.PostCashHandoversRequestObject) (api.PostCashHandoversResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	h, err := s.svc.Cash.Handover(ctx, req.Body.BusinessDate.Time, req.Body.CashierId)
	if err != nil {
		return nil, err
	}
	name, _ := s.d.Q.StaffName(ctx, h.TherapistID)
	return api.PostCashHandovers201JSONResponse{Data: handoverOut(h, name)}, nil
}

func (s *Server) GetCashHandovers(ctx context.Context, req api.GetCashHandoversRequestObject) (api.GetCashHandoversResponseObject, error) {
	rows, err := s.svc.Cash.Handovers(ctx, req.Params.Status, dayPtr(req.Params.Date))
	if err != nil {
		return nil, err
	}
	out := make([]api.CashHandover, len(rows))
	for i, r := range rows {
		out[i] = handoverOut(db.CashHandover{ID: r.ID, TherapistID: r.TherapistID, BranchID: r.BranchID, BusinessDate: r.BusinessDate,
			AmountExpected: r.AmountExpected, AmountReceived: r.AmountReceived, Status: r.Status, CashierID: r.CashierID, Note: r.Note}, r.TherapistName)
	}
	return api.GetCashHandovers200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostCashHandoversIdReceive(ctx context.Context, req api.PostCashHandoversIdReceiveRequestObject) (api.PostCashHandoversIdReceiveResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	h, err := s.svc.Cash.Receive(ctx, req.Id, req.Body.AmountReceived, req.Body.Note)
	if err != nil {
		return nil, err
	}
	name, _ := s.d.Q.StaffName(ctx, h.TherapistID)
	return api.PostCashHandoversIdReceive200JSONResponse{Data: handoverOut(h, name)}, nil
}

func (s *Server) GetCashClosingsPreview(ctx context.Context, req api.GetCashClosingsPreviewRequestObject) (api.GetCashClosingsPreviewResponseObject, error) {
	pv, err := s.svc.Cash.Preview(ctx, dayPtr(req.Params.Date), req.Params.BranchId)
	if err != nil {
		return nil, err
	}
	out := api.CashClosingPreview{BusinessDate: dateOf(&pv.BusinessDate), Expected: pv.Expected, CanClose: pv.CanClose, BlockingReason: pv.Blocking}
	th := make([]api.CashHandover, len(pv.Therapist))
	for i, r := range pv.Therapist {
		th[i] = handoverOut(db.CashHandover{ID: r.ID, TherapistID: r.TherapistID, BusinessDate: r.BusinessDate, AmountExpected: r.AmountExpected,
			AmountReceived: r.AmountReceived, Status: r.Status, CashierID: r.CashierID, Note: r.Note}, r.TherapistName)
	}
	out.TherapistCash = &th
	og := make([]api.Payment, len(pv.OpenGateway))
	for i, y := range pv.OpenGateway {
		og[i] = paymentOut(db.GetPaymentRow{ID: y.ID, InvoiceID: y.InvoiceID, Method: y.Method, Amount: y.Amount, Status: y.Status,
			QrString: y.QrString, VaBank: y.VaBank, VaNumber: y.VaNumber, PaymentUrl: y.PaymentUrl, ExpiresAt: y.ExpiresAt, GatewayRef: y.GatewayRef,
			CreatedAt: y.CreatedAt})
	}
	out.OpenGatewayPayments = &og
	return api.GetCashClosingsPreview200JSONResponse{Data: out}, nil
}

func (s *Server) PostCashClosings(ctx context.Context, req api.PostCashClosingsRequestObject) (api.PostCashClosingsResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	c, err := s.svc.Cash.Close(ctx, req.Body.BusinessDate.Time, req.Body.CountedCash, req.Body.Note)
	if err != nil {
		return nil, err
	}
	exp := map[string]int64{}
	_ = json.Unmarshal(c.Expected, &exp)
	name, _ := s.d.Q.StaffName(ctx, c.ClosedBy)
	return api.PostCashClosings201JSONResponse{Data: api.CashClosing{Id: c.ID, BusinessDate: dateOf(&c.BusinessDate), Expected: &exp,
		CountedCash: ptr(c.CountedCash), Difference: c.Difference, Note: c.Note, ClosedAt: ptr(c.ClosedAt.UTC()), ClosedBy: idName(c.ClosedBy, name)}}, nil
}

var _ = cash.Preview{}

// ---- komisi ----

func commissionOut(sm commissions.Summary) api.CommissionSummary {
	out := api.CommissionSummary{Period: sm.Period.Format("2006-01"), Total: sm.Total, Status: api.CommissionSummaryStatus(sm.Status),
		Sessions: ptr(sm.Sessions), HomeVisits: ptr(sm.HomeVisits), Adjustments: ptr(sm.Adjustment), Staff: idName(sm.StaffID, sm.StaffName)}
	items := make([]api.Commission, len(sm.Items))
	for i, c := range sm.Items {
		var b struct {
			Scope string `json:"scope"`
		}
		_ = json.Unmarshal(c.Basis, &b)
		var d *openapi_types.Date
		if c.SessionStart != nil {
			x := c.SessionStart.In(time.FixedZone("WIB", 7*3600))
			d = datePtr(&x)
		}
		label := map[string]string{"service": "Layanan", "extra_point": "Titik tambahan", "home_visit": "Home visit"}[b.Scope]
		if c.RefundID != nil {
			label = "Koreksi refund"
		}
		items[i] = api.Commission{Id: c.ID, SessionId: c.SessionID, Date: d, PatientInitials: ptr(commissions.Initials(c.PatientName)),
			ServiceName: ptr(label), Amount: c.Amount, Status: api.CommissionStatus(c.Status), IsCorrection: ptr(c.RefundID != nil)}
	}
	out.Items = &items
	return out
}

func (s *Server) GetMeCommissions(ctx context.Context, req api.GetMeCommissionsRequestObject) (api.GetMeCommissionsResponseObject, error) {
	sm, err := s.svc.Commissions.Mine(ctx, req.Params.Period)
	if err != nil {
		return nil, err
	}
	return api.GetMeCommissions200JSONResponse{Data: commissionOut(sm)}, nil
}

func commissionsOut(list []commissions.Summary) []api.CommissionSummary {
	out := make([]api.CommissionSummary, len(list))
	for i, sm := range list {
		out[i] = commissionOut(sm)
	}
	return out
}

func (s *Server) GetCommissions(ctx context.Context, req api.GetCommissionsRequestObject) (api.GetCommissionsResponseObject, error) {
	list, err := s.svc.Commissions.All(ctx, req.Params.Period, req.Params.BranchId)
	if err != nil {
		return nil, err
	}
	return api.GetCommissions200JSONResponse{Data: commissionsOut(list), Page: api.PageInfo{}}, nil
}

func (s *Server) commissionAction(ctx context.Context, b *api.CommissionAction, paid bool) ([]api.CommissionSummary, error) {
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	var on *time.Time
	if b.PaidOn != nil {
		on = ptr(b.PaidOn.Time)
	}
	list, err := s.svc.Commissions.SetStatus(ctx, b.Period, deref(b.StaffIds), paid, on, b.Note)
	if err != nil {
		return nil, err
	}
	return commissionsOut(list), nil
}

func (s *Server) PostCommissionsApprove(ctx context.Context, req api.PostCommissionsApproveRequestObject) (api.PostCommissionsApproveResponseObject, error) {
	out, err := s.commissionAction(ctx, req.Body, false)
	if err != nil {
		return nil, err
	}
	return api.PostCommissionsApprove200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostCommissionsMarkPaid(ctx context.Context, req api.PostCommissionsMarkPaidRequestObject) (api.PostCommissionsMarkPaidResponseObject, error) {
	out, err := s.commissionAction(ctx, req.Body, true)
	if err != nil {
		return nil, err
	}
	return api.PostCommissionsMarkPaid200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

// ---- booking ----

func (s *Server) bookingOut(ctx context.Context, b bookings.Item) api.Booking {
	out := api.Booking{Id: b.ID, Source: api.BookingSource(b.Source), BranchId: ptr(b.BranchID), LocationType: ptr(api.BookingLocationType(b.LocationType)),
		RequestedStart: b.RequestedStart.UTC(), ProposedStart: utcPtr(b.ProposedStart), Note: b.Note, Status: api.BookingStatus(b.Status),
		SlotStillFree: ptr(b.SlotStillFree), SessionId: b.SessionID, CreatedAt: ptr(b.CreatedAt.UTC())}
	out.Service = &struct {
		Id   *openapi_types.UUID `json:"id,omitempty"`
		Name *string             `json:"name,omitempty"`
	}{Id: ptr(b.ServiceID), Name: ptr(b.ServiceName)}
	if b.PatientID != nil && b.PatientName != nil {
		out.Patient = ptr(s.listItem(ctx, listItemSrc{ID: *b.PatientID, Number: deref(b.PatientNumber), Name: *b.PatientName,
			BirthDate: b.PatientBirthDate, Gender: b.PatientGender.Gender, Phone: b.PatientPhone}))
	}
	if len(b.Guest) > 0 && string(b.Guest) != "null" {
		g, _ := rawTo[struct {
			Name  *string `json:"name,omitempty"`
			Phone *string `json:"phone,omitempty"`
		}](b.Guest)
		if !contactAllowed(ctx) && g.Phone != nil {
			g.Phone = maskedPhone(ctx, g.Phone)
		}
		out.Guest = &g
	}
	if b.DpStatus.Valid {
		out.DpStatus = ptr(api.BookingDpStatus(b.DpStatus.InvoiceStatus))
	}
	return out
}

func (s *Server) GetBookings(ctx context.Context, req api.GetBookingsRequestObject) (api.GetBookingsResponseObject, error) {
	list, err := s.svc.Bookings.List(ctx, req.Params.Status, req.Params.BranchId)
	if err != nil {
		return nil, err
	}
	out := make([]api.Booking, len(list))
	for i, b := range list {
		out[i] = s.bookingOut(ctx, b)
	}
	return api.GetBookings200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func decision(b *api.BookingDecision) bookings.Decision {
	if b == nil {
		return bookings.Decision{}
	}
	return bookings.Decision{ProposedStart: b.ProposedStart, TherapistID: b.TherapistId, RoomID: b.RoomId, Reason: b.Reason}
}

func (s *Server) PostBookingsIdAccept(ctx context.Context, req api.PostBookingsIdAcceptRequestObject) (api.PostBookingsIdAcceptResponseObject, error) {
	b, err := s.svc.Bookings.Accept(ctx, req.Id, decision(req.Body))
	if err != nil {
		return nil, err
	}
	return api.PostBookingsIdAccept200JSONResponse{Data: s.bookingOut(ctx, b)}, nil
}

func (s *Server) PostBookingsIdPropose(ctx context.Context, req api.PostBookingsIdProposeRequestObject) (api.PostBookingsIdProposeResponseObject, error) {
	b, err := s.svc.Bookings.Propose(ctx, req.Id, decision(req.Body))
	if err != nil {
		return nil, err
	}
	return api.PostBookingsIdPropose200JSONResponse{Data: s.bookingOut(ctx, b)}, nil
}

func (s *Server) PostBookingsIdReject(ctx context.Context, req api.PostBookingsIdRejectRequestObject) (api.PostBookingsIdRejectResponseObject, error) {
	b, err := s.svc.Bookings.Reject(ctx, req.Id, decision(req.Body))
	if err != nil {
		return nil, err
	}
	return api.PostBookingsIdReject200JSONResponse{Data: s.bookingOut(ctx, b)}, nil
}

// POST /v1/public/bookings (WB-03). TODO(workshop): verifikasi captcha_token (penyedia belum dipilih).
func (s *Server) PostPublicBookings(ctx context.Context, req api.PostPublicBookingsRequestObject) (api.PostPublicBookingsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	if b.CaptchaToken == "" {
		return nil, apperr.Field("captcha_token", "Verifikasi captcha dulu.")
	}
	bk, err := s.svc.Bookings.Create(ctx, bookings.CreateInput{Source: db.BookingSourceWebsite, BranchID: b.BranchId, GuestName: b.Name,
		GuestPhone: b.Phone, ServiceID: b.ServiceId, Start: b.Start, Note: b.Complaint})
	if err != nil {
		return nil, err
	}
	svcName := ""
	if sv, err := s.d.Q.GetService(ctx, bk.ServiceID); err == nil {
		svcName = sv.Name
	}
	// Respons publik tanpa data pasien lain.
	return api.PostPublicBookings201JSONResponse{Data: api.Booking{Id: bk.ID, Source: api.BookingSource(bk.Source), Status: api.BookingStatus(bk.Status),
		RequestedStart: bk.RequestedStart.UTC(), BranchId: ptr(bk.BranchID), Service: &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: ptr(bk.ServiceID), Name: ptr(svcName)}, CreatedAt: ptr(bk.CreatedAt.UTC())}}, nil
}

// ---- laporan, ekspor, audit, rekonsiliasi, kampanye ----

func (s *Server) GetReportsSummary(ctx context.Context, req api.GetReportsSummaryRequestObject) (api.GetReportsSummaryResponseObject, error) {
	r, err := s.svc.Reports.Resolve(ctx, dayOnly(req.Params.From), dayOnly(req.Params.To), req.Params.BranchId)
	if err != nil {
		return nil, err
	}
	sm, err := s.svc.Reports.Summary(ctx, r)
	if err != nil {
		return nil, err
	}
	out := api.ReportSummary{BranchId: ptr(r.Branch), UpdatedAt: ptr(sm.UpdatedAt.UTC()), ReturningPatientsPct: ptr(float32(sm.ReturningPct)),
		SlotUtilizationPct: ptr(float32(sm.UtilizationPct))}
	out.Period.From, out.Period.To = datePtr(&r.From), datePtr(&r.To)
	series := make([]struct {
		Label *string `json:"label,omitempty"`
		Value *int64  `json:"value,omitempty"`
	}, len(sm.Series))
	for i, p := range sm.Series {
		series[i].Label, series[i].Value = ptr(p.Label), ptr(p.Value)
	}
	out.Revenue.Total, out.Revenue.DeltaPct, out.Revenue.Series = ptr(sm.Revenue), ptr(float32(sm.DeltaPct)), &series
	th := make([]struct {
		Name     *string             `json:"name,omitempty"`
		Sessions *int                `json:"sessions,omitempty"`
		StaffId  *openapi_types.UUID `json:"staff_id,omitempty"`
	}, len(sm.ByTherapist))
	for i, t := range sm.ByTherapist {
		th[i].Name, th[i].Sessions, th[i].StaffId = ptr(t.Name), ptr(t.Sessions), ptr(t.StaffID)
	}
	out.SessionsByTherapist = &th
	al := make([]struct {
		Amount   *int64                       `json:"amount"`
		Count    *int                         `json:"count,omitempty"`
		DeepLink *string                      `json:"deep_link,omitempty"`
		Kind     *api.ReportSummaryAlertsKind `json:"kind,omitempty"`
	}, len(sm.Alerts))
	for i, a := range sm.Alerts {
		al[i].Amount, al[i].Count, al[i].DeepLink, al[i].Kind = a.Amount, ptr(a.Count), ptr(a.DeepLink), ptr(api.ReportSummaryAlertsKind(a.Kind))
	}
	out.Alerts = &al
	return api.GetReportsSummary200JSONResponse{Data: out}, nil
}

func dayOnly(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	return ptr(d.Time)
}

func tableOut(t *reports.Table) api.ReportTable {
	out := api.ReportTable{Rows: t.Rows, Totals: &t.Totals}
	if t.Chart != nil {
		out.Chart = &t.Chart
	}
	for _, c := range t.Columns {
		out.Columns = append(out.Columns, struct {
			Key   *string                     `json:"key,omitempty"`
			Label *string                     `json:"label,omitempty"`
			Type  *api.ReportTableColumnsType `json:"type,omitempty"`
		}{Key: ptr(c.Key), Label: ptr(c.Label), Type: ptr(api.ReportTableColumnsType(c.Type))})
	}
	return out
}

func (s *Server) GetReportsReport(ctx context.Context, req api.GetReportsReportRequestObject) (api.GetReportsReportResponseObject, error) {
	r, err := s.svc.Reports.Resolve(ctx, dayOnly(req.Params.From), dayOnly(req.Params.To), req.Params.BranchId)
	if err != nil {
		return nil, err
	}
	group := "day"
	if req.Params.GroupBy != nil {
		group = string(*req.Params.GroupBy)
	}
	t, err := s.svc.Reports.Report(ctx, req.Report, r, group, false)
	if err != nil {
		return nil, err
	}
	return api.GetReportsReport200JSONResponse{Data: tableOut(t)}, nil
}

func exportOut(e db.Export, url *string) api.Export {
	return api.Export{Id: e.ID, Status: api.ExportStatus(e.Status), DownloadUrl: url, CreatedAt: ptr(e.CreatedAt.UTC())}
}

func (s *Server) PostExports(ctx context.Context, req api.PostExportsRequestObject) (api.PostExportsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	r, err := s.svc.Reports.Resolve(ctx, ptr(b.From.Time), ptr(b.To.Time), b.BranchId)
	if err != nil {
		return nil, err
	}
	e, err := s.svc.Reports.Export(ctx, reports.ExportInput{Report: string(b.Report), Range: r, Format: string(b.Format),
		IncludeContacts: deref(b.IncludeContacts), Reason: b.Reason})
	if err != nil {
		return nil, err
	}
	return api.PostExports202JSONResponse{Data: exportOut(e, nil)}, nil
}

func (s *Server) GetExportsId(ctx context.Context, req api.GetExportsIdRequestObject) (api.GetExportsIdResponseObject, error) {
	e, url, err := s.svc.Reports.GetExport(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetExportsId200JSONResponse{Data: exportOut(e, url)}, nil
}

func (s *Server) GetAuditLogs(ctx context.Context, req api.GetAuditLogsRequestObject) (api.GetAuditLogsResponseObject, error) {
	pr := req.Params
	actor, patient := pr.ActorId, pr.PatientId
	rows, next, err := s.svc.Reports.AuditLogs(ctx, actor, patient, pr.Action, dayOnly(pr.From), dayOnly(pr.To), pr.Cursor, 50)
	if err != nil {
		return nil, err
	}
	out := make([]api.AuditLog, len(rows))
	for i, a := range rows {
		out[i] = api.AuditLog{Id: int(a.ID), At: a.At.UTC(), Action: a.Action, ObjectType: ptr(a.ObjectType), ObjectId: a.ObjectID,
			PatientId: a.PatientID, DeviceId: a.DeviceID, Meta: jsonMap(a.Meta)}
		out[i].Actor = &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
			Type *string             `json:"type,omitempty"`
		}{Id: a.ActorID, Name: ptr(a.ActorName), Type: ptr(string(a.ActorType))}
	}
	return api.GetAuditLogs200JSONResponse{Data: out, Page: api.PageInfo{NextCursor: next, HasMore: next != nil}}, nil
}

func settlementOut(x db.GatewaySettlement) api.Settlement {
	return api.Settlement{Id: x.ID, Date: datePtr(&x.SettlementDate), Gateway: ptr(api.SettlementGateway(x.Gateway)), GatewayRef: ptr(x.GatewayRef),
		PaymentId: x.PaymentID, Gross: x.Gross, Mdr: ptr(x.Mdr), Net: ptr(x.Net), MatchStatus: api.SettlementMatchStatus(x.MatchStatus), CheckedNote: x.CheckedNote}
}

func (s *Server) GetReconciliation(ctx context.Context, req api.GetReconciliationRequestObject) (api.GetReconciliationResponseObject, error) {
	rows, err := s.svc.Reports.Settlements(ctx, dayOnly(req.Params.Date), req.Params.Status)
	if err != nil {
		return nil, err
	}
	out := make([]api.Settlement, len(rows))
	for i, x := range rows {
		out[i] = settlementOut(x)
	}
	return api.GetReconciliation200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostReconciliationIdCheck(ctx context.Context, req api.PostReconciliationIdCheckRequestObject) (api.PostReconciliationIdCheckResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	x, err := s.svc.Reports.CheckSettlement(ctx, req.Id, req.Body.Note)
	if err != nil {
		return nil, err
	}
	return api.PostReconciliationIdCheck200JSONResponse{Data: settlementOut(x)}, nil
}

func campaignIn(b *api.CampaignInput) (reports.CampaignInput, error) {
	if b == nil {
		return reports.CampaignInput{}, apperr.ErrBadRequest
	}
	return reports.CampaignInput{Segment: string(b.Segment.Type), Days: deref(b.Segment.Days), TemplateID: b.TemplateId,
		Exclude: deref(b.ExcludePatientIds)}, nil
}

func (s *Server) PostCampaignsPreview(ctx context.Context, req api.PostCampaignsPreviewRequestObject) (api.PostCampaignsPreviewResponseObject, error) {
	in, err := campaignIn(req.Body)
	if err != nil {
		return nil, err
	}
	pv, err := s.svc.Reports.PreviewCampaign(ctx, in)
	if err != nil {
		return nil, err
	}
	rec := make([]api.PatientListItem, 0, min(len(pv.Recipients), 100))
	for i, r := range pv.Recipients {
		if i >= 100 {
			break
		}
		rec = append(rec, s.listItem(ctx, listItemSrc{ID: r.ID, Number: r.Number, Name: r.Name, BirthDate: r.BirthDate, Gender: r.Gender, Phone: r.Phone}))
	}
	out := api.CampaignPreview{RecipientCount: len(pv.Recipients), Recipients: &rec, SampleMessage: ptr(pv.Sample)}
	out.Skipped = &struct {
		OptedOut       *int `json:"opted_out,omitempty"`
		RemindedLast7d *int `json:"reminded_last_7d,omitempty"`
	}{OptedOut: ptr(pv.OptedOut), RemindedLast7d: ptr(pv.RemindedRecent)}
	return api.PostCampaignsPreview200JSONResponse{Data: out}, nil
}

func (s *Server) PostCampaigns(ctx context.Context, req api.PostCampaignsRequestObject) (api.PostCampaignsResponseObject, error) {
	in, err := campaignIn(req.Body)
	if err != nil {
		return nil, err
	}
	id, n, err := s.svc.Reports.SendCampaign(ctx, in)
	if err != nil {
		return nil, err
	}
	var out api.PostCampaigns202JSONResponse
	out.Data.CampaignId, out.Data.Queued = id, n
	return out, nil
}

// ---- pengaturan owner ----

func packageOut(p db.ListPackagesRow) api.Package {
	savings := p.SinglePrice*int64(p.SessionCount) - p.Price
	return api.Package{Id: p.ID, Name: p.Name, SessionCount: int(p.SessionCount), ValidDays: int(p.ValidDays), Price: p.Price,
		ServiceIds: ptr(p.ServiceIds), BranchIds: ptr(p.BranchIds), IsActive: ptr(p.IsActive), SavingsVsSingle: ptr(max(savings, 0))}
}

func (s *Server) GetPackages(ctx context.Context, _ api.GetPackagesRequestObject) (api.GetPackagesResponseObject, error) {
	rows, err := s.svc.Settings.Packages(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Package, len(rows))
	for i, p := range rows {
		out[i] = packageOut(p)
	}
	return api.GetPackages200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func packageIn(b *api.Package) (settings.PackageInput, error) {
	if b == nil {
		return settings.PackageInput{}, apperr.ErrBadRequest
	}
	active := true
	if b.IsActive != nil {
		active = *b.IsActive
	}
	return settings.PackageInput{Name: b.Name, ServiceIDs: deref(b.ServiceIds), BranchIDs: deref(b.BranchIds), SessionCount: b.SessionCount,
		ValidDays: b.ValidDays, Price: b.Price, IsActive: active}, nil
}

func (s *Server) PostPackages(ctx context.Context, req api.PostPackagesRequestObject) (api.PostPackagesResponseObject, error) {
	in, err := packageIn(req.Body)
	if err != nil {
		return nil, err
	}
	p, err := s.svc.Settings.SavePackage(ctx, nil, in, nil)
	if err != nil {
		return nil, err
	}
	return api.PostPackages201JSONResponse{Data: packageOut(p)}, nil
}

func (s *Server) PatchPackagesId(ctx context.Context, req api.PatchPackagesIdRequestObject) (api.PatchPackagesIdResponseObject, error) {
	in, err := packageIn(req.Body)
	if err != nil {
		return nil, err
	}
	ver, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	p, err := s.svc.Settings.SavePackage(ctx, &req.Id, in, ver)
	if err != nil {
		return nil, err
	}
	return api.PatchPackagesId200JSONResponse{Data: packageOut(p)}, nil
}

func voucherOut(v db.ListVouchersRow) api.Voucher {
	out := api.Voucher{Id: ptr(v.ID), Code: v.Code, Type: api.VoucherType(v.Type), Value: int(v.Value), MinAmount: ptr(v.MinAmount),
		ServiceIds: ptr(v.ServiceIds), BranchIds: ptr(v.BranchIds), StartsAt: v.StartsAt.UTC(), EndsAt: v.EndsAt.UTC(),
		QuotaTotal: i32(v.QuotaTotal), QuotaPerPatient: i32(v.QuotaPerPatient), IsActive: ptr(v.IsActive)}
	out.Usage = &struct {
		Count         *int   `json:"count,omitempty"`
		TotalDiscount *int64 `json:"total_discount,omitempty"`
	}{Count: ptr(int(v.UseCount)), TotalDiscount: ptr(v.UseTotal)}
	return out
}

func (s *Server) GetVouchers(ctx context.Context, _ api.GetVouchersRequestObject) (api.GetVouchersResponseObject, error) {
	rows, err := s.svc.Settings.Vouchers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Voucher, len(rows))
	for i, v := range rows {
		out[i] = voucherOut(v)
	}
	return api.GetVouchers200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func voucherIn(b *api.Voucher) (settings.VoucherInput, error) {
	if b == nil {
		return settings.VoucherInput{}, apperr.ErrBadRequest
	}
	active := true
	if b.IsActive != nil {
		active = *b.IsActive
	}
	return settings.VoucherInput{Code: b.Code, Type: string(b.Type), Value: int64(b.Value), MinAmount: deref(b.MinAmount), ServiceIDs: deref(b.ServiceIds),
		BranchIDs: deref(b.BranchIds), StartsAt: b.StartsAt, EndsAt: b.EndsAt, QuotaTotal: b.QuotaTotal, QuotaPerPatient: b.QuotaPerPatient, IsActive: active}, nil
}

func (s *Server) PostVouchers(ctx context.Context, req api.PostVouchersRequestObject) (api.PostVouchersResponseObject, error) {
	in, err := voucherIn(req.Body)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.Settings.SaveVoucher(ctx, nil, in)
	if err != nil {
		return nil, err
	}
	return api.PostVouchers201JSONResponse{Data: voucherOut(v)}, nil
}

func (s *Server) PatchVouchersId(ctx context.Context, req api.PatchVouchersIdRequestObject) (api.PatchVouchersIdResponseObject, error) {
	in, err := voucherIn(req.Body)
	if err != nil {
		return nil, err
	}
	v, err := s.svc.Settings.SaveVoucher(ctx, &req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchVouchersId200JSONResponse{Data: voucherOut(v)}, nil
}

func ruleOut(r db.CommissionRule) api.CommissionRule {
	return api.CommissionRule{Id: ptr(r.ID), Scope: api.CommissionRuleScope(r.Scope), ServiceId: r.ServiceID, StaffId: r.StaffID,
		Type: api.CommissionRuleType(r.Type), Value: int(r.Value), EffectiveFrom: dateOf(&r.EffectiveFrom)}
}

func (s *Server) GetCommissionRules(ctx context.Context, _ api.GetCommissionRulesRequestObject) (api.GetCommissionRulesResponseObject, error) {
	rows, err := s.svc.Settings.CommissionRules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.CommissionRule, len(rows))
	for i, r := range rows {
		out[i] = ruleOut(r)
	}
	return api.GetCommissionRules200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func ruleIn(b *api.CommissionRule) (settings.RuleInput, error) {
	if b == nil {
		return settings.RuleInput{}, apperr.ErrBadRequest
	}
	return settings.RuleInput{Scope: string(b.Scope), ServiceID: b.ServiceId, StaffID: b.StaffId, Type: string(b.Type), Value: int64(b.Value),
		EffectiveFrom: b.EffectiveFrom.Time}, nil
}

func (s *Server) PostCommissionRules(ctx context.Context, req api.PostCommissionRulesRequestObject) (api.PostCommissionRulesResponseObject, error) {
	in, err := ruleIn(req.Body)
	if err != nil {
		return nil, err
	}
	r, err := s.svc.Settings.SaveCommissionRule(ctx, nil, in)
	if err != nil {
		return nil, err
	}
	return api.PostCommissionRules201JSONResponse{Data: ruleOut(r)}, nil
}

func (s *Server) PatchCommissionRulesId(ctx context.Context, req api.PatchCommissionRulesIdRequestObject) (api.PatchCommissionRulesIdResponseObject, error) {
	in, err := ruleIn(req.Body)
	if err != nil {
		return nil, err
	}
	r, err := s.svc.Settings.SaveCommissionRule(ctx, &req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchCommissionRulesId200JSONResponse{Data: ruleOut(r)}, nil
}

func announcementOut(a db.ListAnnouncementsRow) api.Announcement {
	roles := make([]api.AnnouncementRoles, len(a.Roles))
	for i, r := range a.Roles {
		roles[i] = api.AnnouncementRoles(r)
	}
	return api.Announcement{Id: ptr(a.ID), Title: a.Title, Body: a.Body, Roles: roles, BranchIds: ptr(a.BranchIds), SendAt: ptr(a.SendAt.UTC())}
}

func (s *Server) GetAnnouncements(ctx context.Context, _ api.GetAnnouncementsRequestObject) (api.GetAnnouncementsResponseObject, error) {
	rows, err := s.svc.Settings.Announcements(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Announcement, len(rows))
	for i, a := range rows {
		out[i] = announcementOut(a)
	}
	return api.GetAnnouncements200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func announcementIn(b *api.Announcement) (settings.AnnouncementInput, error) {
	if b == nil {
		return settings.AnnouncementInput{}, apperr.ErrBadRequest
	}
	roles := make([]string, len(b.Roles))
	for i, r := range b.Roles {
		roles[i] = string(r)
	}
	return settings.AnnouncementInput{Title: b.Title, Body: b.Body, Roles: roles, BranchIDs: deref(b.BranchIds), SendAt: b.SendAt}, nil
}

func (s *Server) PostAnnouncements(ctx context.Context, req api.PostAnnouncementsRequestObject) (api.PostAnnouncementsResponseObject, error) {
	in, err := announcementIn(req.Body)
	if err != nil {
		return nil, err
	}
	a, err := s.svc.Settings.SaveAnnouncement(ctx, nil, in)
	if err != nil {
		return nil, err
	}
	return api.PostAnnouncements201JSONResponse{Data: announcementOut(a)}, nil
}

func (s *Server) PatchAnnouncementsId(ctx context.Context, req api.PatchAnnouncementsIdRequestObject) (api.PatchAnnouncementsIdResponseObject, error) {
	in, err := announcementIn(req.Body)
	if err != nil {
		return nil, err
	}
	a, err := s.svc.Settings.SaveAnnouncement(ctx, &req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchAnnouncementsId200JSONResponse{Data: announcementOut(a)}, nil
}

func branchIn(b *api.Branch) (settings.BranchInput, error) {
	if b == nil {
		return settings.BranchInput{}, apperr.ErrBadRequest
	}
	active := true
	if b.IsActive != nil {
		active = *b.IsActive
	}
	in := settings.BranchInput{Code: b.Code, Name: b.Name, Address: deref(b.Address), Lat: float64(deref(b.Lat)), Lng: float64(deref(b.Lng)),
		PhoneWa: b.PhoneWa, CheckinRadiusM: deref(b.CheckinRadiusM), TransportRatePerKm: deref(b.TransportRatePerKm), IsActive: active}
	if b.OpeningHours != nil {
		in.OpeningHours = *b.OpeningHours
	}
	if b.Rooms != nil {
		rooms := make([]settings.RoomInput, len(*b.Rooms))
		for i, r := range *b.Rooms {
			id := r.Id
			rooms[i] = settings.RoomInput{ID: &id, Name: r.Name, Capacity: deref(r.Capacity), IsActive: r.IsActive == nil || *r.IsActive}
			if r.Id == uuid.Nil {
				rooms[i].ID = nil
			}
		}
		in.Rooms = &rooms
	}
	return in, nil
}

func (s *Server) branchDetail(ctx context.Context, id uuid.UUID) (api.Branch, error) {
	list, err := s.svc.Catalog.Branches(ctx)
	if err != nil {
		return api.Branch{}, err
	}
	for _, b := range list {
		if b.ID == id {
			return branchOut(b, false), nil
		}
	}
	return api.Branch{}, apperr.NotFound("Cabang tidak ditemukan.")
}

func (s *Server) PostBranches(ctx context.Context, req api.PostBranchesRequestObject) (api.PostBranchesResponseObject, error) {
	in, err := branchIn(req.Body)
	if err != nil {
		return nil, err
	}
	b, err := s.svc.Settings.SaveBranch(ctx, nil, in)
	if err != nil {
		return nil, err
	}
	// Cabang baru belum ada di cache peran pemanggil; tampilkan apa adanya.
	return api.PostBranches201JSONResponse{Data: api.Branch{Id: b.ID, Code: b.Code, Name: b.Name, Address: ptr(b.Address), Lat: ptr(float32(b.Lat)),
		Lng: ptr(float32(b.Lng)), PhoneWa: b.PhoneWa, OpeningHours: jsonMap(b.OpeningHours), CheckinRadiusM: ptr(int(b.CheckinRadiusM)),
		TransportRatePerKm: ptr(b.TransportRatePerKm), IsActive: ptr(b.IsActive), Rooms: &[]api.Room{}}}, nil
}

func (s *Server) PatchBranchesId(ctx context.Context, req api.PatchBranchesIdRequestObject) (api.PatchBranchesIdResponseObject, error) {
	in, err := branchIn(req.Body)
	if err != nil {
		return nil, err
	}
	if _, err := s.svc.Settings.SaveBranch(ctx, &req.Id, in); err != nil {
		return nil, err
	}
	b, err := s.branchDetail(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PatchBranchesId200JSONResponse{Data: b}, nil
}

func pointsRulesOut(r settings.PointsRules) api.PointsRules {
	return api.PointsRules{EarnPerRupiah: ptr(r.EarnPerRupiah), PointValue: ptr(r.PointValue), MaxRedeemPercent: ptr(r.MaxRedeemPercent),
		ExpiryDays: ptr(r.ExpiryDays), ReferralRewardReferrer: ptr(r.ReferralRewardReferrer), ReferralRewardReferee: ptr(r.ReferralRewardReferee)}
}

func (s *Server) GetSettingsPoints(ctx context.Context, _ api.GetSettingsPointsRequestObject) (api.GetSettingsPointsResponseObject, error) {
	r, err := s.svc.Settings.Points(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetSettingsPoints200JSONResponse{Data: pointsRulesOut(r)}, nil
}

func (s *Server) PutSettingsPoints(ctx context.Context, req api.PutSettingsPointsRequestObject) (api.PutSettingsPointsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	r, err := s.svc.Settings.SetPoints(ctx, settings.PointsRules{EarnPerRupiah: deref(b.EarnPerRupiah), PointValue: deref(b.PointValue),
		MaxRedeemPercent: deref(b.MaxRedeemPercent), ExpiryDays: deref(b.ExpiryDays), ReferralRewardReferrer: deref(b.ReferralRewardReferrer),
		ReferralRewardReferee: deref(b.ReferralRewardReferee)})
	if err != nil {
		return nil, err
	}
	return api.PutSettingsPoints200JSONResponse{Data: pointsRulesOut(r)}, nil
}
