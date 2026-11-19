package bookings

import (
	"context"
	"encoding/json"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

// HomeVisitInfo: data yang front desk perlukan untuk memutuskan booking home visit (KS-09).
type HomeVisitInfo struct {
	Address      string   `json:"address"`
	Landmark     string   `json:"landmark,omitempty"`
	Lat          *float64 `json:"lat"`
	Lng          *float64 `json:"lng"`
	DistanceKm   *float64 `json:"distance_km"`
	TransportFee int64    `json:"transport_fee"`
	RatePerKm    int64    `json:"rate_per_km"`
	InArea       bool     `json:"in_area"`
	MaxKm        *float64 `json:"max_km"`
}

func (s *Service) HomeVisitInfo(ctx context.Context, id uuid.UUID) (HomeVisitInfo, error) {
	p := principal.From(ctx)
	if !p.Can(principal.SessionsWrite) {
		return HomeVisitInfo{}, apperr.Forbidden("")
	}
	var b db.Booking
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		b, err = q.GetBookingForUpdate(ctx, id)
		return err
	})
	if app.IsNoRows(err) || (err == nil && !p.InBranch(b.BranchID)) {
		return HomeVisitInfo{}, apperr.NotFound("Booking tidak ditemukan.")
	}
	if err != nil {
		return HomeVisitInfo{}, err
	}
	if b.LocationType != db.LocationTypeHomeVisit {
		return HomeVisitInfo{}, apperr.Conflict("conflict", "Booking ini bukan home visit.")
	}
	var a struct {
		Text     string   `json:"text"`
		Landmark *string  `json:"landmark"`
		Lat      *float64 `json:"lat"`
		Lng      *float64 `json:"lng"`
	}
	_ = json.Unmarshal(b.Address, &a)
	branch, err := s.d.Q.GetBranch(ctx, b.BranchID)
	if err != nil {
		return HomeVisitInfo{}, err
	}
	out := HomeVisitInfo{Address: a.Text, Lat: a.Lat, Lng: a.Lng, RatePerKm: branch.TransportRatePerKm, InArea: true}
	if a.Landmark != nil {
		out.Landmark = *a.Landmark
	}
	if max, ok := sessions.MaxKm(branch); ok {
		out.MaxKm = &max
	}
	if a.Lat != nil && a.Lng != nil {
		km, fee, in := sessions.TransportEstimate(branch, *a.Lat, *a.Lng)
		km = math.Round(km*10) / 10
		out.DistanceKm, out.TransportFee, out.InArea = &km, fee, in
	}
	return out, nil
}
