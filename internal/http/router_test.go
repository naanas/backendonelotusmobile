package http

import (
	nethttp "net/http"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/onelotuspt/api/internal/app"
)

// Router terbentuk tanpa panic (rute manual tidak bentrok dengan rute hasil generate)
// dan rute home visit manual terdaftar.
func TestRouterHomeVisitRoutes(t *testing.T) {
	h := NewRouter(&app.Deps{}, Services{}, nil, "", nil)
	routes, ok := h.(chi.Routes)
	if !ok {
		t.Fatalf("router bukan chi.Routes: %T", h)
	}
	want := map[string]bool{
		"GET /v1/patient/booking-requests":               false,
		"GET /v1/patient/home-visit/estimate":            false,
		"POST /v1/patient/bookings/{id}/accept-proposal": false,
		"GET /v1/geo/search":                             false,
		"GET /v1/geo/reverse":                            false,
		"GET /v1/public/booking-form":                    false,
		"GET /v1/public/booking-form/products":           false,
		"GET /v1/public/booking-form/slots":              false,
		"GET /v1/public/booking-form/availability":       false,
		"GET /v1/public/booking-form/payment-channels":   false,
		"POST /v1/public/booking-form":                   false,
		"POST /v1/public/booking-form/uploads":           false,
		"GET /v1/bookings/{id}/attachments":              false,
		"PUT /v1/patient/intake-files":                   false,
		"POST /v1/patient/bookings/{id}/intake-files":    false,
		"GET /v1/sessions/{id}/intake-attachments":       false,
		"GET /v1/public/booking-form/invoices/{id}":      false,
		"POST /v1/public/booking-form/invoices/{id}/pay": false,
		"PUT /v1/settings/web-booking":                   false,
		"GET /v1/bookings/{id}/home-visit":               false,
	}
	_ = chi.Walk(routes, func(method, route string, _ nethttp.Handler, _ ...func(nethttp.Handler) nethttp.Handler) error {
		if _, ok := want[method+" "+route]; ok {
			want[method+" "+route] = true
		}
		return nil
	})
	for r, found := range want {
		if !found {
			t.Errorf("rute %s tidak terdaftar", r)
		}
	}
}
