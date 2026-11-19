package http

import (
	nethttp "net/http"
	"strconv"

	"github.com/onelotuspt/api/internal/platform/apperr"
)

// Di luar spec: saran alamat & alamat dari GPS untuk form alamat home visit (PS-19).

func floatParam(r *nethttp.Request, k string) *float64 {
	v, err := strconv.ParseFloat(r.URL.Query().Get(k), 64)
	if err != nil {
		return nil
	}
	return &v
}

// GET /v1/geo/search?q=&lat=&lng= — saran alamat (lat/lng opsional: utamakan yang dekat).
func (s *Server) geoSearch(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	if s.svc.Geo == nil {
		apperr.Write(w, r, apperr.New(503, "unavailable", "Pencarian alamat belum aktif."))
		return
	}
	list, err := s.svc.Geo.Search(r.Context(), r.URL.Query().Get("q"), floatParam(r, "lat"), floatParam(r, "lng"))
	if err != nil {
		apperr.Write(w, r, apperr.New(502, "geo_unavailable", "Saran alamat belum bisa dimuat. Ketik alamat secara manual.").WithCause(err))
		return
	}
	writeData(w, list)
}

// GET /v1/geo/reverse?lat=&lng= — alamat terdekat dari titik GPS (null bila tidak ditemukan).
func (s *Server) geoReverse(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	lat, lng := floatParam(r, "lat"), floatParam(r, "lng")
	if lat == nil || lng == nil || *lat < -90 || *lat > 90 || *lng < -180 || *lng > 180 {
		apperr.Write(w, r, apperr.Field("lat", "Titik lokasi tidak valid."))
		return
	}
	if s.svc.Geo == nil {
		writeData(w, nil)
		return
	}
	p, err := s.svc.Geo.Reverse(r.Context(), *lat, *lng)
	if err != nil {
		apperr.Write(w, r, apperr.New(502, "geo_unavailable", "Alamat dari lokasi belum bisa dimuat. Ketik alamat secara manual.").WithCause(err))
		return
	}
	writeData(w, p)
}
