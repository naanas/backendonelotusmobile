package http

import (
	"context"
	"encoding/json"
	"errors"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/catalog"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/records"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/uploads"
)

// ---- rekam sesi ----

func attachmentOut(a db.Attachment) api.Attachment {
	st := api.AttachmentStatus(a.Status)
	if a.Status == db.UploadStatusPending {
		st = api.AttachmentStatus("pending")
	}
	return api.Attachment{Id: a.ID, Kind: api.AttachmentKind(a.Kind), Mime: ptr(a.Mime), SizeBytes: ptr(int(a.SizeBytes)),
		DurationSec: i32(a.DurationSec), Status: st, CreatedAt: ptr(a.CreatedAt.UTC())}
}

func recordOut(r *records.Record) api.SessionRecord {
	out := api.SessionRecord{SessionId: r.SessionID, Complaint: r.Complaint, InjuryId: r.InjuryID, CauseNote: r.CauseNote,
		InjuryDurationValue: i16(r.InjuryDurationValue), PainBefore: i16(r.PainBefore), PainAfter: i16(r.PainAfter),
		Analysis: r.Analysis, Treatments: ptr(r.Treatments), TreatmentNote: r.TreatmentNote, Conclusion: r.Conclusion,
		ExtraPoints: ptr(int(r.ExtraPoints)), InjurySurcharge: ptr(r.InjurySurcharge), SummarySentAt: utcPtr(r.SummarySentAt),
		EditableUntil: ptr(r.EditableUntil.UTC()), UpdatedAt: ptr(r.UpdatedAt.UTC()), Version: int(r.Version),
		CreatedBy: &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: ptr(r.CreatedBy), Name: ptr(r.CreatedByName)}}
	if r.Cause.Valid {
		out.Cause = ptr(api.SessionRecordCause(r.Cause.InjuryCause))
	}
	if r.InjuryDurationUnit.Valid {
		out.InjuryDurationUnit = ptr(api.SessionRecordInjuryDurationUnit(r.InjuryDurationUnit.DurationUnit))
	}
	areas := make([]api.BodyAreaMark, len(r.Areas))
	for i, a := range r.Areas {
		areas[i] = api.BodyAreaMark{AreaCode: a.AreaCode, Side: api.BodyAreaMarkSide(a.Side), Mode: api.BodyAreaMarkMode(a.Mode)}
	}
	out.BodyAreas = &areas
	att := make([]api.Attachment, len(r.Attachments))
	for i, a := range r.Attachments {
		att[i] = attachmentOut(a)
	}
	out.Attachments = &att
	return out
}

func (s *Server) GetSessionsIdRecord(ctx context.Context, req api.GetSessionsIdRecordRequestObject) (api.GetSessionsIdRecordResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	r, err := s.svc.Records.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetSessionsIdRecord200JSONResponse{Data: recordOut(r)}, nil
}

func (s *Server) PutSessionsIdRecord(ctx context.Context, req api.PutSessionsIdRecordRequestObject) (api.PutSessionsIdRecordResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	ver, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	in := records.Input{Complaint: b.Complaint, InjuryID: b.InjuryId, NewInjuryTitle: b.NewInjuryTitle, CauseNote: b.CauseNote,
		InjuryDurationValue: b.InjuryDurationValue, PainBefore: b.PainBefore, PainAfter: b.PainAfter, Analysis: b.Analysis,
		Treatments: deref(b.Treatments), TreatmentNote: b.TreatmentNote, Conclusion: b.Conclusion,
		ExtraPoints: deref(b.ExtraPoints), InjurySurcharge: deref(b.InjurySurcharge), ClientUpdatedAt: b.ClientUpdatedAt}
	if b.Cause != nil {
		in.Cause = ptr(string(*b.Cause))
	}
	if b.InjuryDurationUnit != nil {
		in.InjuryDurationUnit = ptr(string(*b.InjuryDurationUnit))
	}
	for _, a := range deref(b.BodyAreas) {
		in.BodyAreas = append(in.BodyAreas, records.Area{Code: a.AreaCode, Side: string(a.Side), Mode: string(a.Mode)})
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "PUT /v1/sessions/"+req.Id.String()+"/record", b,
		func() (api.SessionRecord, error) {
			r, err := s.svc.Records.Put(ctx, req.Id, in, ver)
			var c *records.ConflictError
			if errors.As(err, &c) {
				return api.SessionRecord{}, apperr.Conflict("edit_conflict", "Rekam sesi sudah diubah di perangkat lain.").
					WithDetails(map[string]any{"server": recordOut(c.Server)})
			}
			if err != nil {
				return api.SessionRecord{}, err
			}
			return recordOut(r), nil
		})
	if err != nil {
		return nil, err
	}
	return api.PutSessionsIdRecord200JSONResponse{Data: out}, nil
}

func (s *Server) DeleteSessionsIdRecord(ctx context.Context, req api.DeleteSessionsIdRecordRequestObject) (api.DeleteSessionsIdRecordResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if err := s.svc.Records.Delete(ctx, req.Id); err != nil {
		return nil, err
	}
	return api.DeleteSessionsIdRecord204Response{}, nil
}

func (s *Server) PostSessionsIdRecordSendSummary(ctx context.Context, req api.PostSessionsIdRecordSendSummaryRequestObject) (api.PostSessionsIdRecordSendSummaryResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if err := s.svc.Records.SendSummary(ctx, req.Id); err != nil {
		return nil, err
	}
	return api.PostSessionsIdRecordSendSummary202Response{}, nil
}

func revisionOut(r db.ListRevisionsRow) api.Revision {
	out := api.Revision{Id: int(r.ID), Kind: api.RevisionKind(r.Kind), At: r.At.UTC(), Version: i32(r.Version),
		Actor: &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: ptr(r.ActorID), Name: ptr(r.ActorName)}}
	if len(r.Snapshot) > 0 {
		out.Snapshot = jsonMap(r.Snapshot)
	}
	return out
}

func (s *Server) PostSessionsIdRecordAddenda(ctx context.Context, req api.PostSessionsIdRecordAddendaRequestObject) (api.PostSessionsIdRecordAddendaResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	r, err := s.svc.Records.Addendum(ctx, req.Id, req.Body.Text)
	if err != nil {
		return nil, err
	}
	return api.PostSessionsIdRecordAddenda201JSONResponse{Data: revisionOut(r)}, nil
}

func (s *Server) GetSessionsIdRecordRevisions(ctx context.Context, req api.GetSessionsIdRecordRevisionsRequestObject) (api.GetSessionsIdRecordRevisionsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	rows, err := s.svc.Records.Revisions(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	out := make([]api.Revision, len(rows))
	for i, r := range rows {
		out[i] = revisionOut(r)
	}
	return api.GetSessionsIdRecordRevisions200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

// ---- unggah & lampiran ----

func (s *Server) PostUploads(ctx context.Context, req api.PostUploadsRequestObject) (api.PostUploadsResponseObject, error) {
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/uploads", b, func() (api.UploadTicket, error) {
		t, err := s.svc.Uploads.RequestUpload(ctx, uploads.Request{ID: b.Id, OwnerType: string(b.OwnerType), OwnerID: b.OwnerId,
			Kind: string(b.Kind), Mime: b.Mime, SizeBytes: int64(b.SizeBytes), DurationSec: b.DurationSec})
		if err != nil {
			return api.UploadTicket{}, err
		}
		return api.UploadTicket{AttachmentId: t.Attachment.ID, UploadUrl: t.UploadURL, Method: ptr(api.PUT),
			Headers: &map[string]string{"Content-Type": t.Attachment.Mime}, ExpiresAt: ptr(t.ExpiresAt.UTC())}, nil
	})
	if err != nil {
		return nil, err
	}
	return api.PostUploads201JSONResponse{Data: out}, nil
}

func (s *Server) PostUploadsIdComplete(ctx context.Context, req api.PostUploadsIdCompleteRequestObject) (api.PostUploadsIdCompleteResponseObject, error) {
	a, err := s.svc.Uploads.Complete(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostUploadsIdComplete200JSONResponse{Data: attachmentOut(a)}, nil
}

func (s *Server) GetAttachmentsIdUrl(ctx context.Context, req api.GetAttachmentsIdUrlRequestObject) (api.GetAttachmentsIdUrlResponseObject, error) {
	url, exp, err := s.svc.Uploads.URL(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetAttachmentsIdUrl200JSONResponse{Data: api.SignedUrl{Url: url, ExpiresAt: ptr(exp.UTC())}}, nil
}

// ---- home visit ----

func (s *Server) homeVisitOut(ctx context.Context, h *sessions.HomeVisitView) api.HomeVisit {
	out := api.HomeVisit{Session: s.sessionOut(ctx, &h.View), MedicalAlert: h.MedicalAlert, CallVia: h.CallVia,
		CheckinAt: utcPtr(h.Visit.CheckinAt), CheckoutAt: utcPtr(h.Visit.CheckoutAt), CancelledOnSite: ptr(h.Visit.CancelledOnSite),
		TransportFee: ptr(h.Visit.TransportFee)}
	if h.View.PatientPhone != nil {
		out.ContactPhoneMasked = ptr(phone.Mask(*h.View.PatientPhone))
	}
	if km, err := h.Visit.DistanceKm.Float64Value(); err == nil && km.Valid {
		out.DistanceKm = ptr(float32(km.Float64))
	}
	list, _ := rawTo[[]struct {
		Checked *bool   `json:"checked,omitempty"`
		Item    *string `json:"item,omitempty"`
	}](h.Visit.Checklist)
	out.Checklist = &list
	return out
}

func (s *Server) GetSessionsIdHomeVisit(ctx context.Context, req api.GetSessionsIdHomeVisitRequestObject) (api.GetSessionsIdHomeVisitResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	h, err := s.svc.Sessions.HomeVisit(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetSessionsIdHomeVisit200JSONResponse{Data: s.homeVisitOut(ctx, h)}, nil
}

func checkIn(b *api.CheckIn) (sessions.CheckInInput, error) {
	if b == nil {
		return sessions.CheckInInput{}, apperr.ErrBadRequest
	}
	return sessions.CheckInInput{Lat: float64(b.Lat), Lng: float64(b.Lng), AccuracyM: float64(b.AccuracyM), ManualReason: b.ManualReason}, nil
}

func (s *Server) PostSessionsIdHomeVisitCheckIn(ctx context.Context, req api.PostSessionsIdHomeVisitCheckInRequestObject) (api.PostSessionsIdHomeVisitCheckInResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	in, err := checkIn(req.Body)
	if err != nil {
		return nil, err
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/sessions/"+req.Id.String()+"/home-visit/check-in", req.Body,
		func() (api.HomeVisit, error) {
			h, err := s.svc.Sessions.CheckIn(ctx, req.Id, in)
			if err != nil {
				return api.HomeVisit{}, err
			}
			return s.homeVisitOut(ctx, h), nil
		})
	if err != nil {
		return nil, err
	}
	return api.PostSessionsIdHomeVisitCheckIn200JSONResponse{Data: out}, nil
}

func (s *Server) PostSessionsIdHomeVisitCheckOut(ctx context.Context, req api.PostSessionsIdHomeVisitCheckOutRequestObject) (api.PostSessionsIdHomeVisitCheckOutResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	h, err := s.svc.Sessions.CheckOut(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostSessionsIdHomeVisitCheckOut200JSONResponse{Data: s.homeVisitOut(ctx, h)}, nil
}

func (s *Server) PutSessionsIdHomeVisitChecklist(ctx context.Context, req api.PutSessionsIdHomeVisitChecklistRequestObject) (api.PutSessionsIdHomeVisitChecklistResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	items := make([]sessions.ChecklistItem, len(req.Body.Checklist))
	for i, it := range req.Body.Checklist {
		items[i] = sessions.ChecklistItem{Item: deref(it.Item), Checked: deref(it.Checked)}
	}
	h, err := s.svc.Sessions.SetChecklist(ctx, req.Id, items)
	if err != nil {
		return nil, err
	}
	return api.PutSessionsIdHomeVisitChecklist200JSONResponse{Data: s.homeVisitOut(ctx, h)}, nil
}

func (s *Server) PostSessionsIdHomeVisitCancel(ctx context.Context, req api.PostSessionsIdHomeVisitCancelRequestObject) (api.PostSessionsIdHomeVisitCancelResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	h, err := s.svc.Sessions.CancelOnSite(ctx, req.Id, req.Body.Reason)
	if err != nil {
		return nil, err
	}
	return api.PostSessionsIdHomeVisitCancel200JSONResponse{Data: s.homeVisitOut(ctx, h)}, nil
}

// ---- katalog ----

func (s *Server) GetBodyAreas(ctx context.Context, _ api.GetBodyAreasRequestObject) (api.GetBodyAreasResponseObject, error) {
	rows, err := s.svc.Catalog.BodyAreas(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.BodyArea, len(rows))
	for i, r := range rows {
		out[i] = api.BodyArea{Code: r.Code, Name: r.Name}
	}
	return api.GetBodyAreas200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func serviceOut(r db.ListServicesRow) api.Service {
	return api.Service{Id: r.ID, Name: r.Name, Category: r.Category, DurationMin: int(r.DurationMin), Price: r.Price,
		PricePerExtraPoint: ptr(r.PricePerExtraPoint), InjurySurcharge: ptr(r.InjurySurcharge), MemberPrice: r.MemberPrice,
		HomeVisitAllowed: ptr(r.HomeVisitAllowed), IsActive: ptr(r.IsActive), Version: ptr(int(r.Version)), BranchIds: ptr(r.BranchIds)}
}

func (s *Server) GetServices(ctx context.Context, _ api.GetServicesRequestObject) (api.GetServicesResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	rows, err := s.svc.Catalog.Services(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Service, len(rows))
	for i, r := range rows {
		out[i] = serviceOut(r)
	}
	return api.GetServices200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func serviceInput(b *api.Service) (catalog.ServiceInput, error) {
	if b == nil {
		return catalog.ServiceInput{}, apperr.ErrBadRequest
	}
	active := true
	if b.IsActive != nil {
		active = *b.IsActive
	}
	return catalog.ServiceInput{Name: b.Name, Category: b.Category, DurationMin: b.DurationMin, Price: b.Price,
		PricePerExtraPoint: deref(b.PricePerExtraPoint), InjurySurcharge: deref(b.InjurySurcharge), MemberPrice: b.MemberPrice,
		HomeVisitAllowed: deref(b.HomeVisitAllowed), IsActive: active, BranchIDs: b.BranchIds}, nil
}

func (s *Server) PostServices(ctx context.Context, req api.PostServicesRequestObject) (api.PostServicesResponseObject, error) {
	in, err := serviceInput(req.Body)
	if err != nil {
		return nil, err
	}
	r, err := s.svc.Catalog.CreateService(ctx, in)
	if err != nil {
		return nil, err
	}
	return api.PostServices201JSONResponse{Data: serviceOut(r)}, nil
}

func (s *Server) PatchServicesId(ctx context.Context, req api.PatchServicesIdRequestObject) (api.PatchServicesIdResponseObject, error) {
	in, err := serviceInput(req.Body)
	if err != nil {
		return nil, err
	}
	ver, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	r, err := s.svc.Catalog.UpdateService(ctx, req.Id, in, ver)
	if err != nil {
		return nil, err
	}
	return api.PatchServicesId200JSONResponse{Data: serviceOut(r)}, nil
}

func branchOut(b catalog.Branch, withToken bool) api.Branch {
	rooms := make([]api.Room, len(b.Rooms))
	for i, r := range b.Rooms {
		rooms[i] = api.Room{Id: r.ID, Name: r.Name, Capacity: ptr(int(r.Capacity)), IsActive: ptr(r.IsActive)}
	}
	return api.Branch{Id: b.ID, Code: b.Code, Name: b.Name, Address: ptr(b.Address), Lat: ptr(float32(b.Lat)),
		Lng: ptr(float32(b.Lng)), PhoneWa: b.PhoneWa, OpeningHours: jsonMap(b.OpeningHours), CheckinRadiusM: ptr(int(b.CheckinRadiusM)),
		TransportRatePerKm: ptr(b.TransportRatePerKm), IsActive: ptr(b.IsActive), Rooms: &rooms}
}

func (s *Server) GetBranches(ctx context.Context, _ api.GetBranchesRequestObject) (api.GetBranchesResponseObject, error) {
	// Pasien (booking PS-08): cabang aktif tanpa ruang.
	if principal.From(ctx).IsPatient() {
		rows, err := s.d.Q.ActiveBranches(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]api.Branch, len(rows))
		for i, b := range rows {
			out[i] = branchOut(catalog.Branch{Branch: b, Rooms: []db.Room{}}, false)
		}
		return api.GetBranches200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
	}
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	rows, err := s.svc.Catalog.Branches(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Branch, len(rows))
	for i, b := range rows {
		out[i] = branchOut(b, false)
	}
	return api.GetBranches200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func templateOut(t db.Template) api.Template {
	content := map[string]any{}
	_ = json.Unmarshal(t.Content, &content)
	return api.Template{Id: ptr(t.ID), Kind: api.TemplateKind(t.Kind), ServiceId: t.ServiceID, Key: t.Key, Title: t.Title,
		Content: content, IsActive: ptr(t.IsActive)}
}

func (s *Server) GetTemplates(ctx context.Context, _ api.GetTemplatesRequestObject) (api.GetTemplatesResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	rows, err := s.svc.Catalog.Templates(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Template, len(rows))
	for i, t := range rows {
		out[i] = templateOut(t)
	}
	return api.GetTemplates200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func templateInput(b *api.Template) (catalog.TemplateInput, error) {
	if b == nil {
		return catalog.TemplateInput{}, apperr.ErrBadRequest
	}
	active := true
	if b.IsActive != nil {
		active = *b.IsActive
	}
	return catalog.TemplateInput{Kind: string(b.Kind), ServiceID: b.ServiceId, Key: b.Key, Title: b.Title, Content: b.Content, IsActive: active}, nil
}

func (s *Server) PostTemplates(ctx context.Context, req api.PostTemplatesRequestObject) (api.PostTemplatesResponseObject, error) {
	in, err := templateInput(req.Body)
	if err != nil {
		return nil, err
	}
	t, err := s.svc.Catalog.SaveTemplate(ctx, nil, in)
	if err != nil {
		return nil, err
	}
	return api.PostTemplates201JSONResponse{Data: templateOut(t)}, nil
}

func (s *Server) PatchTemplatesId(ctx context.Context, req api.PatchTemplatesIdRequestObject) (api.PatchTemplatesIdResponseObject, error) {
	in, err := templateInput(req.Body)
	if err != nil {
		return nil, err
	}
	t, err := s.svc.Catalog.SaveTemplate(ctx, &req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchTemplatesId200JSONResponse{Data: templateOut(t)}, nil
}

// ---- bekal offline (§9.6) ----

func (s *Server) GetMeOfflineBundle(ctx context.Context, req api.GetMeOfflineBundleRequestObject) (api.GetMeOfflineBundleResponseObject, error) {
	p, err := asStaff(ctx)
	if err != nil {
		return nil, err
	}
	day := s.d.Now().In(sessions.Jakarta)
	if req.Params.Date != nil {
		day = *dayPtr(req.Params.Date)
	}
	in := sessions.ListInput{Date: &day, Limit: ptr(100)}
	if !p.Can(principal.SessionsReadAll) {
		in.TherapistID = &p.ID
	}
	views, _, err := s.svc.Sessions.List(ctx, in)
	if err != nil {
		return nil, err
	}
	out := api.OfflineBundle{GeneratedAt: s.d.Now().UTC(), Sessions: ptr(s.sessionsOut(ctx, views))}
	seen := map[openapi_types.UUID]bool{}
	overviews := []api.PatientOverview{}
	for _, v := range views {
		if seen[v.Session.PatientID] {
			continue
		}
		seen[v.Session.PatientID] = true
		o, err := s.GetPatientsIdOverview(ctx, api.GetPatientsIdOverviewRequestObject{Id: v.Session.PatientID})
		if err != nil {
			return nil, err
		}
		overviews = append(overviews, o.(api.GetPatientsIdOverview200JSONResponse).Data)
	}
	out.Patients = &overviews
	if t, err := s.GetTemplates(ctx, api.GetTemplatesRequestObject{}); err == nil {
		out.Templates = ptr(t.(api.GetTemplates200JSONResponse).Data)
	} else {
		return nil, err
	}
	if b, err := s.GetBodyAreas(ctx, api.GetBodyAreasRequestObject{}); err == nil {
		out.BodyAreas = ptr(b.(api.GetBodyAreas200JSONResponse).Data)
	} else {
		return nil, err
	}
	if sv, err := s.GetServices(ctx, api.GetServicesRequestObject{}); err == nil {
		out.Services = ptr(sv.(api.GetServices200JSONResponse).Data)
	} else {
		return nil, err
	}
	return api.GetMeOfflineBundle200JSONResponse{Data: out}, nil
}
