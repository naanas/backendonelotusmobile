package http

import (
	"encoding/json"
	nethttp "net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// Di luar spec: alur home visit (PS-08/PS-10, KS-09).

func writeData(w nethttp.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": v})
}

// signedIn: rute manual tidak lewat requireAuth; token tidak sah → 401 seperti rute lain.
func signedIn(w nethttp.ResponseWriter, r *nethttp.Request) bool {
	if err, _ := r.Context().Value(authErrKey{}).(error); err != nil {
		apperr.Write(w, r, err)
		return false
	}
	if principal.From(r.Context()) == nil {
		apperr.Write(w, r, apperr.ErrAuthExpired)
		return false
	}
	return true
}

func uuidParam(w nethttp.ResponseWriter, r *nethttp.Request, raw, field string) (uuid.UUID, bool) {
	id, err := uuid.Parse(raw)
	if err != nil {
		apperr.Write(w, r, apperr.Field(field, "Tidak valid."))
		return uuid.Nil, false
	}
	return id, true
}

// GET /v1/patient/home-visit/estimate?branch_id=&service_id=&address_id=
func (s *Server) patientHomeVisitEstimate(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	q := r.URL.Query()
	branch, ok := uuidParam(w, r, q.Get("branch_id"), "branch_id")
	if !ok {
		return
	}
	svc, ok := uuidParam(w, r, q.Get("service_id"), "service_id")
	if !ok {
		return
	}
	addr, ok := uuidParam(w, r, q.Get("address_id"), "address_id")
	if !ok {
		return
	}
	e, err := s.svc.PatientApp.EstimateHomeVisit(r.Context(), branch, svc, addr)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, e)
}

// GET /v1/patient/booking-requests — booking yang belum jadi sesi (menunggu / usulan / ditolak).
func (s *Server) patientBookingRequests(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	list, err := s.svc.PatientApp.BookingRequests(r.Context())
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, list)
}

// POST /v1/patient/bookings/{id}/accept-proposal — setujui jam usulan klinik → sesi terkonfirmasi.
func (s *Server) patientAcceptProposal(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	if err := s.svc.PatientApp.AcceptProposal(r.Context(), id); err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, map[string]any{"ok": true})
}

// GET /v1/bookings/{id}/home-visit — alamat, jarak & estimasi transport untuk front desk.
func (s *Server) bookingHomeVisit(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	info, err := s.svc.Bookings.HomeVisitInfo(r.Context(), id)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, info)
}
