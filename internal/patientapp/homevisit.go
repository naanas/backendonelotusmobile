package patientapp

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/sessions"
)

// Estimate: perkiraan biaya home visit sebelum diajukan (PS-08). Biaya transport memakai rumus yang sama
// dengan saat sesi dibuat (sessions.TransportEstimate), jadi angka ini = yang ditagihkan bila jarak tidak berubah.
type Estimate struct {
	DistanceKm   float64  `json:"distance_km"`
	TransportFee int64    `json:"transport_fee"`
	RatePerKm    int64    `json:"rate_per_km"`
	ServicePrice int64    `json:"service_price"`
	Total        int64    `json:"total"`
	InArea       bool     `json:"in_area"`
	MaxKm        *float64 `json:"max_km"`
}

func estimateFor(branch db.Branch, servicePrice int64, lat, lng float64) Estimate {
	km, fee, in := sessions.TransportEstimate(branch, lat, lng)
	e := Estimate{DistanceKm: math.Round(km*10) / 10, TransportFee: fee, RatePerKm: branch.TransportRatePerKm,
		ServicePrice: servicePrice, Total: servicePrice + fee, InArea: in}
	if max, ok := sessions.MaxKm(branch); ok {
		e.MaxKm = &max
	}
	return e
}

// EstimateHomeVisit: cabang + layanan + alamat tersimpan pasien.
func (s *Service) EstimateHomeVisit(ctx context.Context, branchID, serviceID, addressID uuid.UUID) (Estimate, error) {
	pid, err := Me(ctx)
	if err != nil {
		return Estimate{}, err
	}
	addr, err := s.d.Q.GetPatientAddress(ctx, db.GetPatientAddressParams{ID: addressID, PatientID: pid})
	if app.IsNoRows(err) {
		return Estimate{}, apperr.Field("address_id", "Alamat tidak ditemukan.")
	}
	if err != nil {
		return Estimate{}, err
	}
	branch, err := s.d.Q.GetBranch(ctx, branchID)
	if app.IsNoRows(err) {
		return Estimate{}, apperr.Field("branch_id", "Cabang tidak ditemukan.")
	}
	if err != nil {
		return Estimate{}, err
	}
	svc, err := s.d.Q.GetService(ctx, serviceID)
	if app.IsNoRows(err) {
		return Estimate{}, apperr.Field("service_id", "Layanan tidak ditemukan.")
	}
	if err != nil {
		return Estimate{}, err
	}
	return estimateFor(branch, svc.Price, addr.Lat, addr.Lng), nil
}

// Request: permintaan booking yang belum jadi sesi (menunggu / diusulkan jam lain / ditolak / kedaluwarsa)
// untuk layar Jadwal saya. Yang sudah diterima tampil sebagai sesi.
type Request struct {
	ID             uuid.UUID  `json:"id"`
	Status         string     `json:"status"`
	LocationType   string     `json:"location_type"`
	ServiceID      uuid.UUID  `json:"service_id"`
	ServiceName    string     `json:"service_name"`
	DurationMin    int32      `json:"duration_min"`
	BranchID       uuid.UUID  `json:"branch_id"`
	RequestedStart time.Time  `json:"requested_start"`
	ProposedStart  *time.Time `json:"proposed_start"`
	Address        string     `json:"address,omitempty"`
	RejectReason   *string    `json:"reject_reason"`
	Note           *string    `json:"note"`
	CreatedAt      time.Time  `json:"created_at"`
	Estimate       *Estimate  `json:"estimate,omitempty"`
}

// BookingRequests: menunggu & diusulkan, ditambah yang ditolak/kedaluwarsa 14 hari terakhir (supaya pasien tahu).
func (s *Service) BookingRequests(ctx context.Context) ([]Request, error) {
	pid, err := Me(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Q.ListBookings(ctx, db.ListBookingsParams{PatientID: &pid})
	if err != nil {
		return nil, err
	}
	since := s.d.Now().AddDate(0, 0, -14)
	branches := map[uuid.UUID]*db.Branch{}
	prices := map[uuid.UUID]int64{}
	out := []Request{}
	for _, b := range rows {
		switch b.Status {
		case db.BookingStatusPending, db.BookingStatusProposed:
		case db.BookingStatusRejected, db.BookingStatusExpired:
			at := b.CreatedAt
			if b.RespondedAt != nil {
				at = *b.RespondedAt
			}
			if at.Before(since) {
				continue
			}
		default:
			continue
		}
		r := Request{ID: b.ID, Status: string(b.Status), LocationType: string(b.LocationType), ServiceID: b.ServiceID,
			ServiceName: b.ServiceName, DurationMin: b.ServiceDuration, BranchID: b.BranchID, RequestedStart: b.RequestedStart,
			ProposedStart: b.ProposedStart, RejectReason: b.RejectReason, Note: b.Note, CreatedAt: b.CreatedAt}
		if b.LocationType == db.LocationTypeHomeVisit && len(b.Address) > 0 {
			var a struct {
				Text string   `json:"text"`
				Lat  *float64 `json:"lat"`
				Lng  *float64 `json:"lng"`
			}
			_ = json.Unmarshal(b.Address, &a)
			r.Address = a.Text
			if a.Lat != nil && a.Lng != nil {
				br := branches[b.BranchID]
				if br == nil {
					if x, err := s.d.Q.GetBranch(ctx, b.BranchID); err == nil {
						br = &x
						branches[b.BranchID] = br
					}
				}
				price, ok := prices[b.ServiceID]
				if !ok {
					if sv, err := s.d.Q.GetService(ctx, b.ServiceID); err == nil {
						price = sv.Price
						prices[b.ServiceID] = price
					}
				}
				if br != nil {
					e := estimateFor(*br, price, *a.Lat, *a.Lng)
					r.Estimate = &e
				}
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// AcceptProposal: pasien menyetujui jam usulan klinik.
func (s *Service) AcceptProposal(ctx context.Context, id uuid.UUID) error {
	pid, err := Me(ctx)
	if err != nil {
		return err
	}
	return s.bookings.AcceptProposal(ctx, id, pid)
}
