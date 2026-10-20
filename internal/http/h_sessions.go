package http

import (
	"context"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

// ---- serializer sesi ----

func (s *Server) lateThreshold(ctx context.Context) time.Duration {
	min := 15
	_, _ = s.d.ConfigValue(ctx, "late_threshold_min", &min)
	return time.Duration(min) * time.Minute
}

func (s *Server) sessionsOut(ctx context.Context, rows []sessions.View) []api.Session {
	late := s.lateThreshold(ctx)
	out := make([]api.Session, len(rows))
	for i := range rows {
		out[i] = s.sessionOutWith(ctx, &rows[i], late)
	}
	return out
}

func (s *Server) sessionOut(ctx context.Context, v *sessions.View) api.Session {
	return s.sessionOutWith(ctx, v, s.lateThreshold(ctx))
}

func (s *Server) sessionOutWith(ctx context.Context, v *sessions.View, late time.Duration) api.Session {
	ss := v.Session
	lt := api.SessionLocationType(ss.LocationType)
	out := api.Session{Id: ss.ID, BranchId: ptr(ss.BranchID), Status: api.SessionStatus(ss.Status), StatusReason: ss.StatusReason,
		ScheduledStart: ss.ScheduledStart.UTC(), ScheduledEnd: ptr(ss.ScheduledEnd.UTC()), StartedAt: utcPtr(ss.StartedAt),
		EndedAt: utcPtr(ss.EndedAt), IsWalkIn: ptr(ss.IsWalkIn), NeedsAction: ptr(ss.NeedsAction), LocationType: &lt,
		RecordComplete: ptr(v.RecordComplete), IsNewPatient: ptr(v.IsNewPatient), ChangedSinceSeen: ptr(false),
		IsLate:  ptr(ss.Status == db.SessionStatusScheduled && s.d.Now().After(ss.ScheduledStart.Add(late))),
		Version: int(ss.Version)}
	out.Patient = s.listItem(ctx, listItemSrc{ID: ss.PatientID, Number: v.PatientNumber, Name: v.PatientName,
		BirthDate: v.PatientBirthDate, Gender: v.PatientGender, Phone: v.PatientPhone, Archived: v.PatientArchived})
	out.Service.Id, out.Service.Name, out.Service.DurationMin = ptr(ss.ServiceID), ptr(v.ServiceName), ptr(int(v.ServiceDuration))
	if ss.TherapistID != nil {
		out.Therapist = &struct {
			Id   *openapi_types.UUID `json:"id,omitempty"`
			Name *string             `json:"name,omitempty"`
		}{Id: ss.TherapistID, Name: v.TherapistName}
	}
	if ss.RoomID != nil && v.RoomName != nil {
		out.Room = &api.Room{Id: *ss.RoomID, Name: *v.RoomName, Capacity: i32(v.RoomCapacity)}
	}
	if v.InvoiceStatus.Valid {
		out.PaymentStatus = ptr(api.SessionPaymentStatus(v.InvoiceStatus.InvoiceStatus))
	}
	if len(ss.Address) > 0 && string(ss.Address) != "null" {
		addr, _ := rawTo[struct {
			Landmark *string  `json:"landmark"`
			Lat      *float32 `json:"lat,omitempty"`
			Lng      *float32 `json:"lng,omitempty"`
			Text     *string  `json:"text,omitempty"`
		}](ss.Address)
		if !contactAllowed(ctx) && !s.homeVisitContact(ctx, ss) {
			addr.Text, addr.Lat, addr.Lng, addr.Landmark = nil, nil, nil, nil
		}
		out.Address = &addr
	}
	return out
}

// homeVisitContact: terapis boleh melihat alamat & HP pasien saat home visit-nya aktif (§5 ◐).
func (s *Server) homeVisitContact(ctx context.Context, ss db.Session) bool {
	p := principal.From(ctx)
	if ss.LocationType != db.LocationTypeHomeVisit || ss.TherapistID == nil || *ss.TherapistID != p.ID {
		return false
	}
	switch ss.Status {
	case db.SessionStatusScheduled, db.SessionStatusArrived, db.SessionStatusInProgress:
		return true
	}
	return false
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func i32(p *int32) *int {
	if p == nil {
		return nil
	}
	return ptr(int(*p))
}

func dayPtr(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, sessions.Jakarta)
	return &t
}

// ---- endpoint sesi ----

func (s *Server) GetSessions(ctx context.Context, req api.GetSessionsRequestObject) (api.GetSessionsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	pr := req.Params
	rows, info, err := s.svc.Sessions.List(ctx, sessions.ListInput{Date: dayPtr(pr.Date), From: dayPtr(pr.From), To: dayPtr(pr.To),
		TherapistID: pr.TherapistId, BranchID: pr.BranchId, Status: pr.Status, Cursor: pr.Cursor})
	if err != nil {
		return nil, err
	}
	return api.GetSessions200JSONResponse{Data: s.sessionsOut(ctx, rows), Page: pageInfo(info)}, nil
}

func (s *Server) PostSessions(ctx context.Context, req api.PostSessionsRequestObject) (api.PostSessionsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	in := sessions.CreateInput{ID: b.Id, PatientID: b.PatientId, ServiceID: b.ServiceId, TherapistID: b.TherapistId,
		AnyTherapist: deref(b.AnyTherapist), RoomID: b.RoomId, LocationType: string(b.LocationType), AddressID: b.AddressId,
		Start: b.Start, WalkIn: deref(b.WalkIn), Note: b.Note, Notify: deref(b.NotifyPatient)}
	if b.Address != nil {
		in.Address = *b.Address
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/sessions", b, func() (api.Session, error) {
		v, err := s.svc.Sessions.Create(ctx, in)
		if err != nil {
			return api.Session{}, err
		}
		return s.sessionOut(ctx, v), nil
	})
	if err != nil {
		return nil, err
	}
	return api.PostSessions201JSONResponse{Data: out}, nil
}

func (s *Server) GetSessionsId(ctx context.Context, req api.GetSessionsIdRequestObject) (api.GetSessionsIdResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	v, err := s.svc.Sessions.Get(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.GetSessionsId200JSONResponse{Data: s.sessionOut(ctx, v)}, nil
}

func (s *Server) PatchSessionsId(ctx context.Context, req api.PatchSessionsIdRequestObject) (api.PatchSessionsIdResponseObject, error) {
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
	in := sessions.UpdateInput{Start: b.Start, Note: b.Note, Notify: deref(b.NotifyPatient)}
	// Field yang dikirim (termasuk null) dianggap diubah.
	raw := rawBody(ctx)
	if _, ok := raw["therapist_id"]; ok {
		in.TherapistID = &b.TherapistId
	}
	if _, ok := raw["room_id"]; ok {
		in.RoomID = &b.RoomId
	}
	v, err := s.svc.Sessions.Update(ctx, req.Id, in, ver)
	if err != nil {
		return nil, err
	}
	return api.PatchSessionsId200JSONResponse{Data: s.sessionOut(ctx, v)}, nil
}

func (s *Server) PostSessionsIdTransitions(ctx context.Context, req api.PostSessionsIdTransitionsRequestObject) (api.PostSessionsIdTransitionsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	out, err := idempotent(ctx, s, req.Params.IdempotencyKey, "POST /v1/sessions/"+req.Id.String()+"/transitions", b,
		func() (api.Session, error) {
			v, err := s.svc.Sessions.Transition(ctx, req.Id, sessions.TransitionInput{Action: string(b.Action), Reason: b.Reason, At: b.At})
			if err != nil {
				return api.Session{}, err
			}
			return s.sessionOut(ctx, v), nil
		})
	if err != nil {
		return nil, err
	}
	return api.PostSessionsIdTransitions200JSONResponse{Data: out}, nil
}

func (s *Server) PostSessionsIdRescheduleRequests(ctx context.Context, req api.PostSessionsIdRescheduleRequestsRequestObject) (api.PostSessionsIdRescheduleRequestsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	if _, err := s.svc.Sessions.RequestReschedule(ctx, req.Id, req.Body.Reason, req.Body.ProposedStart); err != nil {
		return nil, err
	}
	return api.PostSessionsIdRescheduleRequests201Response{}, nil
}

func (s *Server) PostSessionsBulkReassign(ctx context.Context, req api.PostSessionsBulkReassignRequestObject) (api.PostSessionsBulkReassignResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	items := make([]sessions.BulkItem, len(req.Body.Items))
	for i, it := range req.Body.Items {
		items[i] = sessions.BulkItem{SessionID: it.SessionId, Start: it.Start, TherapistID: it.TherapistId}
	}
	rows, err := s.svc.Sessions.BulkReassign(ctx, items, deref(req.Body.MessagePreviewOnly))
	if err != nil {
		return nil, err
	}
	return api.PostSessionsBulkReassign200JSONResponse{Data: s.sessionsOut(ctx, rows), Page: api.PageInfo{}}, nil
}

func (s *Server) GetSlots(ctx context.Context, req api.GetSlotsRequestObject) (api.GetSlotsResponseObject, error) {
	p := principal.From(ctx)
	if !p.IsStaff() && !p.IsPatient() {
		return nil, apperr.Forbidden("")
	}
	pr := req.Params
	if pr.ServiceId == nil {
		return nil, apperr.Field("service_id", "Pilih layanan.")
	}
	if p.IsPatient() && pr.BranchId == nil {
		return nil, apperr.Field("branch_id", "Pilih cabang.")
	}
	day := s.d.Now().In(sessions.Jakarta)
	if pr.Date != nil {
		day = *dayPtr(pr.Date)
	}
	loc := "clinic"
	if pr.LocationType != nil {
		loc = string(*pr.LocationType)
	}
	slots, err := s.svc.Sessions.Slots(ctx, sessions.SlotInput{BranchID: pr.BranchId, ServiceID: *pr.ServiceId, Date: day,
		TherapistID: pr.TherapistId, LocationType: loc})
	if err != nil {
		return nil, err
	}
	out := make([]api.Slot, len(slots))
	for i, x := range slots {
		ids := x.TherapistIDs
		out[i] = api.Slot{Start: x.Start, End: x.End, Available: x.Available, RoomId: x.RoomID, TherapistIds: &ids}
	}
	return api.GetSlots200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func blockOut(b db.AvailabilityBlock) api.AvailabilityBlock {
	return api.AvailabilityBlock{Id: ptr(b.ID), StartsAt: b.StartsAt.UTC(), EndsAt: b.EndsAt.UTC(), Reason: b.Reason, Rrule: b.Rrule}
}

func leaveOut(l db.LeaveRequest, affected *int) api.LeaveRequest {
	st := api.LeaveRequestStatus(l.Status)
	return api.LeaveRequest{Id: ptr(l.ID), StartsAt: l.StartsAt.UTC(), EndsAt: l.EndsAt.UTC(), AllDay: ptr(l.AllDay),
		ReasonCode: l.ReasonCode, Note: l.Note, Status: &st, AffectedSessions: affected}
}

func (s *Server) GetTherapistsIdWeek(ctx context.Context, req api.GetTherapistsIdWeekRequestObject) (api.GetTherapistsIdWeekResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	start := s.d.Now().In(sessions.Jakarta)
	if req.Params.WeekStart != nil {
		start = *dayPtr(req.Params.WeekStart)
	} else {
		start = start.AddDate(0, 0, -((int(start.Weekday()) + 6) % 7)) // Senin
	}
	days, err := s.svc.Sessions.TherapistWeek(ctx, req.Id, start)
	if err != nil {
		return nil, err
	}
	type dayOut = struct {
		Blocks   *[]api.AvailabilityBlock `json:"blocks,omitempty"`
		Date     *openapi_types.Date      `json:"date,omitempty"`
		Leave    *api.LeaveRequest        `json:"leave"`
		Opening  *[][]string              `json:"opening,omitempty"`
		Sessions *[]api.Session           `json:"sessions,omitempty"`
	}
	list := make([]dayOut, len(days))
	for i, d := range days {
		bl := make([]api.AvailabilityBlock, len(d.Blocks))
		for j, b := range d.Blocks {
			bl[j] = blockOut(b)
		}
		date := d.Date
		list[i] = dayOut{Blocks: &bl, Date: datePtr(&date), Opening: ptr(d.Opening), Sessions: ptr(s.sessionsOut(ctx, d.Sessions))}
		if d.Leave != nil {
			list[i].Leave = ptr(leaveOut(*d.Leave, nil))
		}
	}
	return api.GetTherapistsIdWeek200JSONResponse{Data: api.WeekSchedule{Days: &list}}, nil
}

func (s *Server) PostAvailabilityBlocks(ctx context.Context, req api.PostAvailabilityBlocksRequestObject) (api.PostAvailabilityBlocksResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	out, err := s.svc.Sessions.CreateBlock(ctx, sessions.BlockInput{ID: b.Id, StartsAt: b.StartsAt, EndsAt: b.EndsAt, Rrule: b.Rrule, Reason: b.Reason})
	if err != nil {
		return nil, err
	}
	return api.PostAvailabilityBlocks201JSONResponse{Data: blockOut(out)}, nil
}

func (s *Server) DeleteAvailabilityBlocksId(ctx context.Context, req api.DeleteAvailabilityBlocksIdRequestObject) (api.DeleteAvailabilityBlocksIdResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	if err := s.svc.Sessions.DeleteBlock(ctx, req.Id); err != nil {
		return nil, err
	}
	return api.DeleteAvailabilityBlocksId204Response{}, nil
}

func (s *Server) PostLeaveRequests(ctx context.Context, req api.PostLeaveRequestsRequestObject) (api.PostLeaveRequestsResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil {
		return nil, apperr.ErrBadRequest
	}
	allDay := true
	if b.AllDay != nil {
		allDay = *b.AllDay
	}
	lv, err := s.svc.Sessions.CreateLeave(ctx, sessions.LeaveInput{StartsAt: b.StartsAt, EndsAt: b.EndsAt, AllDay: allDay,
		ReasonCode: b.ReasonCode, Note: b.Note})
	if err != nil {
		return nil, err
	}
	return api.PostLeaveRequests201JSONResponse{Data: leaveOut(lv.LeaveRequest, ptr(lv.AffectedSessions))}, nil
}

func (s *Server) PostLeaveRequestsIdCancel(ctx context.Context, req api.PostLeaveRequestsIdCancelRequestObject) (api.PostLeaveRequestsIdCancelResponseObject, error) {
	if _, err := asStaff(ctx); err != nil {
		return nil, err
	}
	lv, err := s.svc.Sessions.CancelLeave(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	return api.PostLeaveRequestsIdCancel200JSONResponse{Data: leaveOut(lv.LeaveRequest, nil)}, nil
}
