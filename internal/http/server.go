// Package http: router chi untuk One Lotus API v1. Rute & tipe dari internal/http/api (oapi-codegen);
// endpoint yang belum dikerjakan dijawab 501 oleh api.StrictUnimplemented.
package http

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/staff"
)

// Services: semua service modul yang dipakai handler.
type Services struct {
	Auth      *auth.Service
	Staff     *staff.Service
	Approvals *approvals.Service
	Notify    *notify.Service
}

// Server mengimplementasikan api.StrictServerInterface. Method yang belum ada di sini
// jatuh ke StrictUnimplemented (501).
type Server struct {
	api.StrictUnimplemented
	d   *app.Deps
	svc Services
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewRouter: /v1/* (API aplikasi) + mount lain (mis. website di /api).
func NewRouter(d *app.Deps, svc Services, mounts map[string]nethttp.Handler) nethttp.Handler {
	s := &Server{d: d, svc: svc}
	r := chi.NewRouter()
	r.Use(requestMeta, recoverer, accessLog)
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
