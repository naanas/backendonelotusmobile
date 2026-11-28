package http

import (
	"context"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

// ---- serializer sesi ----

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
