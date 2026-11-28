package http

import (
	nethttp "net/http"
	"regexp"
	"sort"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/onelotuspt/api/internal/app"
)

// Endpoint yang dipakai aplikasi mobile (onelotusmobile), website (formulir booking onelotusweb) & webhook
// pembayaran/WhatsApp. Router harus memuat persis daftar ini (rute /v1/klinik dipasang terpisah, lihat klinik.Routes).
// Menambah endpoint: daftarkan di sini juga, setelah dipakai aplikasi/website.
var wantRoutes = []string{
	"GET /v1/app/config",
	"GET /v1/attachments/{}/content",
	"POST /v1/auth/logout",
	"POST /v1/auth/patient/login",
	"POST /v1/auth/patient/otp",
	"POST /v1/auth/patient/otp/verify",
	"POST /v1/auth/patient/password/reset",
	"POST /v1/auth/patient/register",
	"POST /v1/auth/refresh",
	"POST /v1/auth/staff/first-login",
	"POST /v1/auth/staff/forgot",
	"POST /v1/auth/staff/login",
	"POST /v1/auth/staff/password",
	"GET /v1/bookings/{}/attachments",
	"GET /v1/branches",
	"GET /v1/geo/reverse",
	"GET /v1/geo/search",
	"GET /v1/me",
	"POST /v1/me/devices",
	"GET /v1/notifications",
	"POST /v1/notifications/read-all",
	"POST /v1/patient/account/deletion",
	"GET /v1/patient/addresses",
	"POST /v1/patient/addresses",
	"DELETE /v1/patient/addresses/{}",
	"PATCH /v1/patient/addresses/{}",
	"GET /v1/patient/bookings",
	"GET /v1/patient/booking-requests",
	"POST /v1/patient/bookings",
	"POST /v1/patient/bookings/{}/accept-proposal",
	"POST /v1/patient/bookings/{}/cancel",
	"POST /v1/patient/bookings/{}/intake-files",
	"POST /v1/patient/bookings/{}/reschedule",
	"GET /v1/patient/catalog",
	"GET /v1/patient/consent",
	"POST /v1/patient/consent",
	"GET /v1/patient/home-visit/estimate",
	"PUT /v1/patient/intake-files",
	"GET /v1/patient/invoices",
	"POST /v1/patient/invoices/{}/pay",
	"POST /v1/patient/link",
	"GET /v1/patient/packages",
	"POST /v1/patient/packages/purchase",
	"GET /v1/patient/payment-channels",
	"GET /v1/patient/profile",
	"PATCH /v1/patient/profile",
	"POST /v1/patient/register",
	"GET /v1/patient/sessions",
	"GET /v1/public/booking-form",
	"POST /v1/public/booking-form",
	"GET /v1/public/booking-form/availability",
	"GET /v1/public/booking-form/invoices/{}",
	"POST /v1/public/booking-form/invoices/{}/pay",
	"GET /v1/public/booking-form/payment-channels",
	"GET /v1/public/booking-form/products",
	"GET /v1/public/booking-form/slots",
	"POST /v1/public/booking-form/uploads",
	"GET /v1/receipts/{}",
	"GET /v1/receipts/{}/pdf",
	"GET /v1/slots",
	"POST /v1/webhooks/payments/dupay",
	"POST /v1/webhooks/payments/tripay",
	"POST /v1/webhooks/whatsapp",
}

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

func TestRouterOnlyUsedEndpoints(t *testing.T) {
	h := NewRouter(&app.Deps{}, Services{}, nil, "", nil)
	routes, ok := h.(chi.Routes)
	if !ok {
		t.Fatalf("router bukan chi.Routes: %T", h)
	}
	got := map[string]bool{}
	_ = chi.Walk(routes, func(method, route string, _ nethttp.Handler, _ ...func(nethttp.Handler) nethttp.Handler) error {
		got[method+" "+pathParam.ReplaceAllString(route, "{}")] = true
		return nil
	})
	want := map[string]bool{}
	for _, r := range wantRoutes {
		want[r] = true
		if !got[r] {
			t.Errorf("rute %s tidak terdaftar", r)
		}
	}
	var extra []string
	for r := range got {
		if !want[r] {
			extra = append(extra, r)
		}
	}
	sort.Strings(extra)
	for _, r := range extra {
		t.Errorf("rute %s terdaftar tapi tidak dipakai aplikasi/website", r)
	}
}
