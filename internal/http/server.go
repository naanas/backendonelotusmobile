// Package http: router chi untuk One Lotus API v1. Rute & tipe dari internal/http/api (oapi-codegen);
// endpoint yang belum dikerjakan dijawab 501 oleh api.StrictUnimplemented.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	nethttp "net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/approvals"
	"github.com/onelotuspt/api/internal/auth"
	"github.com/onelotuspt/api/internal/billing"
	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/cash"
	"github.com/onelotuspt/api/internal/catalog"
	"github.com/onelotuspt/api/internal/commissions"
	"github.com/onelotuspt/api/internal/events"
	"github.com/onelotuspt/api/internal/exercises"
	"github.com/onelotuspt/api/internal/geo"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/klinik"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/patientapp"
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/records"
	"github.com/onelotuspt/api/internal/reports"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/settings"
	"github.com/onelotuspt/api/internal/staff"
	"github.com/onelotuspt/api/internal/uploads"
	"github.com/onelotuspt/api/internal/webform"
)

// Services: semua service modul yang dipakai handler.
type Services struct {
	Auth      *auth.Service
	Staff     *staff.Service
	Approvals *approvals.Service
	Notify    *notify.Service
	Patients  *patients.Service
	Sessions  *sessions.Service
	Records   *records.Service
	Uploads   *uploads.Service
	Catalog   *catalog.Service

	Billing     *billing.Service
	Cash        *cash.Service
	Commissions *commissions.Service
	Bookings    *bookings.Service
	Reports     *reports.Service
	Settings    *settings.Service
	Exercises   *exercises.Service
	PatientApp  *patientapp.Service
	Geo         *geo.Service
	WebForm     *webform.Service
	// Klinik: menu staf versi Laravel (Data Pasien, Rekap, Formulir, Export, User Management) di /v1/klinik.
	Klinik *klinik.Service
}

// Server mengimplementasikan api.StrictServerInterface. Method yang belum ada di sini
// jatuh ke StrictUnimplemented (501).
type Server struct {
	api.StrictUnimplemented
	d   *app.Deps
	svc Services
	// Bus: event untuk SSE GET /v1/events.
	Bus *events.Bus
	// WhatsAppWebhookSecret: header X-Webhook-Secret dari penyedia WA (WA_WEBHOOK_SECRET).
	WhatsAppWebhookSecret string
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewRouter: /v1/* (API aplikasi) + mount lain (mis. website di /api).
func NewRouter(d *app.Deps, svc Services, bus *events.Bus, waSecret string, mounts map[string]nethttp.Handler) nethttp.Handler {
	klinik.AuthErr = func(ctx context.Context) error { err, _ := ctx.Value(authErrKey{}).(error); return err }
	s := &Server{d: d, svc: svc, Bus: bus, WhatsAppWebhookSecret: waSecret}
	r := chi.NewRouter()
	r.Use(requestMeta, recoverer, accessLog, keepPatchBody, keepWebhookBody)
	for prefix, h := range mounts {
		r.Mount(prefix, h)
	}
	r.Group(func(r chi.Router) {
		r.Use(s.authenticate, s.appGate)
		strict := api.NewStrictHandlerWithOptions(s, []api.StrictMiddlewareFunc{s.requireAuth},
			api.StrictHTTPServerOptions{
				RequestErrorHandlerFunc:  func(w nethttp.ResponseWriter, r *nethttp.Request, err error) { apperr.Write(w, r, badRequest(err)) },
				ResponseErrorHandlerFunc: writeError,
			})
		api.HandlerWithOptions(strict, api.ChiServerOptions{
			BaseRouter:       r,
			ErrorHandlerFunc: func(w nethttp.ResponseWriter, r *nethttp.Request, err error) { apperr.Write(w, r, badRequest(err)) },
		})
		// SSE perlu streaming langsung (menimpa rute strict GET /v1/events).
		r.Get("/v1/events", s.events)
		// Di luar spec: tagihan sebuah sesi (kartu sesi KS-01/TR-10 → KS-09/TR-10).
		r.Get("/v1/sessions/{id}/invoice", s.sessionInvoice)
		// Di luar spec: signed URL foto bukti transfer (KS-15).
		r.Get("/v1/payments/{id}/proof", s.paymentProof)
		// Di luar spec: isi lampiran lewat API (dienkripsi/didekripsi server; storage tak pernah dibuka ke klien).
		r.Put("/v1/uploads/{id}/content", s.uploadContent)
		r.Get("/v1/attachments/{id}/content", s.attachmentContent)
		// Di luar spec: kanal bayar + logo + biaya admin dari Dupay (PS-08/PS-09).
		r.Get("/v1/patient/payment-channels", s.patientPaymentChannels)
		// Di luar spec: alur home visit — estimasi biaya, permintaan booking, setujui usulan jam, info untuk front desk.
		r.Get("/v1/patient/home-visit/estimate", s.patientHomeVisitEstimate)
		r.Get("/v1/patient/booking-requests", s.patientBookingRequests)
		r.Post("/v1/patient/bookings/{id}/accept-proposal", s.patientAcceptProposal)
		r.Get("/v1/bookings/{id}/home-visit", s.bookingHomeVisit)
		// Di luar spec: saran alamat (ketik) & alamat dari GPS — form alamat home visit (PS-19).
		r.Get("/v1/geo/search", s.geoSearch)
		r.Get("/v1/geo/reverse", s.geoReverse)
		// Di luar spec: formulir booking website tanpa login (pengganti Google Form) + toggle bayar online (owner).
		r.Get("/v1/public/booking-form", s.webFormInfo)
		r.Get("/v1/public/booking-form/products", s.webFormProducts)
		r.Get("/v1/public/booking-form/slots", s.webFormSlots)
		r.Get("/v1/public/booking-form/availability", s.webFormAvailability)
		r.Get("/v1/public/booking-form/payment-channels", s.webFormChannels)
		r.Post("/v1/public/booking-form", s.webFormSubmit)
		r.Post("/v1/public/booking-form/uploads", s.webFormUpload)
		r.Get("/v1/bookings/{id}/attachments", s.bookingAttachments)
		r.Put("/v1/patient/intake-files", s.patientIntakeUpload)
		r.Post("/v1/patient/bookings/{id}/intake-files", s.patientAttachIntake)
		r.Get("/v1/sessions/{id}/intake-attachments", s.sessionIntakeAttachments)
		r.Get("/v1/public/booking-form/invoices/{id}", s.webFormInvoice)
		r.Post("/v1/public/booking-form/invoices/{id}/pay", s.webFormPay)
		r.Get("/v1/settings/web-booking", s.webBookingSettings)
		r.Put("/v1/settings/web-booking", s.webBookingSettings)
		// Webhook Dupay Orchestrator
		r.Post("/v1/webhooks/payments/dupay", s.webhookDupay)
		// Menu staf versi Laravel (admin & terapis).
		if svc.Klinik != nil {
			r.Route("/v1/klinik", svc.Klinik.Routes)
		}
	})
	r.NotFound(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		apperr.Write(w, r, apperr.NotFound("Alamat API tidak dikenal."))
	})
	r.MethodNotAllowed(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		apperr.Write(w, r, apperr.New(nethttp.StatusMethodNotAllowed, "not_found", "Metode tidak didukung."))
	})
	return r
}

func writeError(w nethttp.ResponseWriter, r *nethttp.Request, err error) {
	if errors.Is(err, api.ErrNotImplemented) {
		apperr.Write(w, r, apperr.ErrNotImpl)
		return
	}
	apperr.Write(w, r, err)
}

func badRequest(err error) error {
	var e *apperr.Error
	if errors.As(err, &e) {
		return e
	}
	return apperr.Validation(map[string]string{"_": "Format permintaan tidak valid: " + err.Error()})
}

// ---- middleware ----

func requestMeta(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		rid := r.Header.Get("X-Request-Id")
		if rid == "" {
			rid = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", rid)
		ip := r.Header.Get("X-Forwarded-For")
		if i := strings.IndexByte(ip, ','); i >= 0 {
			ip = ip[:i]
		}
		ip = strings.TrimSpace(ip)
		if ip == "" {
			ip, _, _ = net.SplitHostPort(r.RemoteAddr)
		}
		if net.ParseIP(ip) == nil {
			ip = ""
		}
		m := principal.Meta{RequestID: rid, IP: ip, DeviceID: r.Header.Get("X-Device-Id"),
			AppVer: r.Header.Get("X-App-Version"), UserAgent: r.UserAgent()}
		next.ServeHTTP(w, r.WithContext(principal.WithMeta(r.Context(), m)))
	})
}

func recoverer(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		defer func() {
			if v := recover(); v != nil {
				slog.Error("panic", "value", v, "stack", string(debug.Stack()))
				apperr.Write(w, r, apperr.Internal(errors.New("panic")))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	nethttp.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) { s.status = code; s.ResponseWriter.WriteHeader(code) }

// Flush meneruskan flush (SSE).
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(nethttp.Flusher); ok {
		f.Flush()
	}
}

func accessLog(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		slog.Info("http", "method", r.Method, "path", r.URL.Path, "status", sw.status,
			"ms", time.Since(start).Milliseconds(), "request_id", principal.MetaFrom(r.Context()).RequestID)
	})
}

type authErrKey struct{}

// authenticate membaca Bearer token (bila ada). Gagal tidak langsung ditolak: requireAuth yang memutuskan
// berdasarkan apakah endpoint butuh login.
func (s *Server) authenticate(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		claims, err := s.d.Signer.Parse(strings.TrimSpace(h[len("Bearer "):]))
		if err != nil {
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, authErrKey{}, apperr.ErrAuthExpired)))
			return
		}
		p, err := s.svc.Auth.Authenticate(ctx, claims, r.Header.Get("X-Branch-Id"))
		if err != nil {
			next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, authErrKey{}, err)))
			return
		}
		next.ServeHTTP(w, r.WithContext(principal.With(ctx, p)))
	})
}

// Endpoint yang tetap boleh dipanggil saat must_change_password (§4).
var allowedDuringPwChange = map[string]bool{
	"PostAuthStaffFirstLogin": true, "GetMe": true, "GetAppConfig": true, "PostAuthLogout": true, "PostAuthRefresh": true,
}

func (s *Server) requireAuth(f api.StrictHandlerFunc, op string) api.StrictHandlerFunc {
	return func(ctx context.Context, w nethttp.ResponseWriter, r *nethttp.Request, req any) (any, error) {
		if ctx.Value(api.BearerScopes) == nil {
			return f(ctx, w, r, req) // endpoint publik
		}
		if err, _ := ctx.Value(authErrKey{}).(error); err != nil {
			return nil, err
		}
		p := principal.From(ctx)
		if p == nil {
			return nil, apperr.ErrAuthExpired
		}
		if p.MustChangePassword && !allowedDuringPwChange[op] {
			return nil, apperr.ErrPwChange
		}
		return f(ctx, w, r, req)
	}
}

// appGate: pemeliharaan (503) & versi minimum (426), kecuali GET /v1/app/config (UM-02/UM-03).
func (s *Server) appGate(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if r.URL.Path == "/v1/app/config" || strings.HasPrefix(r.URL.Path, "/v1/webhooks/") {
			next.ServeHTTP(w, r)
			return
		}
		ctx := r.Context()
		var maint struct {
			Active bool `json:"active"`
		}
		if ok, err := s.d.ConfigValue(ctx, "maintenance", &maint); err == nil && ok && maint.Active {
			apperr.Write(w, r, apperr.ErrMaintenance)
			return
		}
		if ver := principal.MetaFrom(ctx).AppVer; ver != "" {
			var minVer map[string]string
			if ok, err := s.d.ConfigValue(ctx, "min_app_version", &minVer); err == nil && ok {
				kind := "staff"
				if p := principal.From(ctx); p.IsPatient() || strings.HasPrefix(r.URL.Path, "/v1/patient/") ||
					strings.HasPrefix(r.URL.Path, "/v1/auth/patient/") {
					kind = "patient"
				}
				if min := minVer[kind]; min != "" && OlderVersion(ver, min) {
					apperr.Write(w, r, apperr.ErrOutdated)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// OlderVersion: semver sederhana "1.2.3" (bagian non-angka diabaikan).
func OlderVersion(v, min string) bool {
	pa, pb := versionParts(v), versionParts(min)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func versionParts(v string) [3]int {
	var out [3]int
	v = strings.SplitN(strings.TrimPrefix(v, "v"), "+", 2)[0]
	for i, part := range strings.SplitN(v, ".", 3) {
		n, _ := strconv.Atoi(strings.SplitN(part, "-", 2)[0])
		out[i] = n
	}
	return out
}

// ---- helper handler ----

func asStaff(ctx context.Context) (*principal.Principal, error) {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return nil, apperr.Forbidden("Endpoint ini khusus staf.")
	}
	return p, nil
}

func can(ctx context.Context, perm string) (*principal.Principal, error) {
	p, err := asStaff(ctx)
	if err != nil {
		return nil, err
	}
	if !p.Can(perm) {
		return nil, apperr.Forbidden("")
	}
	return p, nil
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func rawTo[T any](raw json.RawMessage) (T, error) {
	var v T
	if len(raw) == 0 {
		return v, nil
	}
	err := json.Unmarshal(raw, &v)
	return v, err
}

type rawBodyKey struct{}

// keepPatchBody menyimpan isi JSON PATCH agar handler bisa membedakan field dikirim null vs tidak dikirim.
func keepPatchBody(next nethttp.Handler) nethttp.Handler {
	return nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if r.Method == nethttp.MethodPatch && r.Body != nil {
			b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err == nil {
				m := map[string]json.RawMessage{}
				_ = json.Unmarshal(b, &m)
				r = r.WithContext(context.WithValue(r.Context(), rawBodyKey{}, m))
				r.Body = io.NopCloser(bytes.NewReader(b))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }

func rawBody(ctx context.Context) map[string]json.RawMessage {
	m, _ := ctx.Value(rawBodyKey{}).(map[string]json.RawMessage)
	return m
}
