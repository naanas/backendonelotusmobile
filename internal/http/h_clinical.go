package http

import (
	"context"

	"github.com/onelotuspt/api/internal/catalog"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/principal"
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

// ---- unggah & lampiran ----

// ---- home visit ----

// ---- katalog ----

func serviceOut(r db.ListServicesRow) api.Service {
	return api.Service{Id: r.ID, Name: r.Name, Category: r.Category, DurationMin: int(r.DurationMin), Price: r.Price,
		PricePerExtraPoint: ptr(r.PricePerExtraPoint), InjurySurcharge: ptr(r.InjurySurcharge), MemberPrice: r.MemberPrice,
		HomeVisitAllowed: ptr(r.HomeVisitAllowed), IsActive: ptr(r.IsActive), Version: ptr(int(r.Version)), BranchIds: ptr(r.BranchIds)}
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

// ---- bekal offline (§9.6) ----
