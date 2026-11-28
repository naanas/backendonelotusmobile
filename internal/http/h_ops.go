package http

import (
	"context"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
)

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
		out.Patient = ptr(s.listItem(ctx, listItemSrc{ID: *b.PatientID, Number: b.PatientNumber, Name: *b.PatientName,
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

// ---- paket ----

func packageOut(p db.ListPackagesRow) api.Package {
	savings := p.SinglePrice*int64(p.SessionCount) - p.Price
	return api.Package{Id: p.ID, Name: p.Name, SessionCount: int(p.SessionCount), ValidDays: int(p.ValidDays), Price: p.Price,
		ServiceIds: ptr(p.ServiceIds), BranchIds: ptr(p.BranchIds), IsActive: ptr(p.IsActive), SavingsVsSingle: ptr(max(savings, 0))}
}
