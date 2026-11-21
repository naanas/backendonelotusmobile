// Package klinik: API One Lotus yang mengikuti sistem Laravel lama (data pasien, pemeriksaan, rekap, export,
// formulir pendaftaran, user management). Dua peran: admin & user (terapis).
package klinik

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Server struct {
	db       *pgxpool.Pool
	tokenTTL time.Duration
	login    *loginGuard
}

func New(db *pgxpool.Pool, tokenDays int) *Server {
	return &Server{db: db, tokenTTL: time.Duration(tokenDays) * 24 * time.Hour, login: newLoginGuard()}
}

// Routes: semua endpoint. corsOrigin kosong = tanpa CORS (aplikasi mobile & server Next.js tidak membutuhkannya).
func (s *Server) Routes(corsOrigin string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP, middleware.Recoverer, middleware.Logger, cors(corsOrigin))
	r.Use(middleware.Timeout(60 * time.Second))

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	r.Route("/v1", func(r chi.Router) {
		r.Post("/login", s.handleLogin)
		r.Post("/formulir", s.handleFormulirKirim) // publik — dipanggil server Next.js

		r.Group(func(r chi.Router) {
			r.Use(s.auth)
			r.Post("/logout", s.handleLogout)
			r.Get("/me", s.handleMe)

			r.Get("/pasien", s.handlePasienList)
			r.Post("/pasien", s.handlePasienCreate)
			r.Get("/pasien/{id}", s.handlePasienDetail)
			r.Put("/pasien/{id}", s.handlePasienUpdate)
			r.Delete("/pasien/{id}", s.handlePasienDelete)
			r.Post("/pasien/{id}/perawatan", s.handlePerawatanCreate)

			r.Get("/perawatan/{id}", s.handlePerawatanGet)
			r.Put("/perawatan/{id}", s.handlePerawatanUpdate)
			r.Delete("/perawatan/{id}", s.handlePerawatanDelete)

			r.Get("/rekap", s.handleRekap)
			r.Get("/export", s.handleExport)

			r.Get("/formulir", s.handleFormulirList)
			r.Post("/formulir/{id}/tambah-pasien", s.handleFormulirTambahPasien)

			r.Group(func(r chi.Router) {
				r.Use(adminOnly)
				r.Get("/users", s.handleUserList)
				r.Post("/users", s.handleUserCreate)
				r.Delete("/users/{id}", s.handleUserDelete)
				r.Put("/users/{id}/password", s.handleUserPassword)
			})
		})
	})
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusNotFound, "Halaman tidak ditemukan.")
	})
	return r
}

func cors(origin string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if origin != "" && r.Header.Get("Origin") == origin {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				h.Set("Vary", "Origin")
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---- respons -----------------------------------------------------------------

// Bentuk respons: sukses {"data": ...}; gagal {"error": {"message": "...", "fields": {...}}}.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, v any) { writeJSON(w, http.StatusOK, map[string]any{"data": v}) }
func created(w http.ResponseWriter, v any) {
	writeJSON(w, http.StatusCreated, map[string]any{"data": v})
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg}})
}

// failCode: error dengan kode mesin (mis. "auth_invalid" saat login salah, supaya aplikasi tidak
// menganggapnya sesi berakhir).
func failCode(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

func failFields(w http.ResponseWriter, fields map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
		"error": map[string]any{"message": "Periksa kembali isian yang ditandai.", "fields": fields},
	})
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("ERROR %s %s: %v", r.Method, r.URL.Path, err)
	fail(w, http.StatusInternalServerError, "Terjadi kesalahan di server. Coba lagi.")
}

// dbFail: pgx.ErrNoRows → 404, selain itu 500.
func dbFail(w http.ResponseWriter, r *http.Request, err error, notFound string) {
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, notFound)
		return
	}
	serverError(w, r, err)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		fail(w, http.StatusBadRequest, "Format data tidak valid.")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusNotFound, "Data tidak ditemukan.")
		return 0, false
	}
	return id, true
}

// ---- nilai -------------------------------------------------------------------

// nowUTC: Laravel menyimpan waktu UTC tanpa zona (config app.timezone = UTC); kolom `timestamp`.
func nowUTC() time.Time { return time.Now().UTC().Truncate(time.Second) }

const (
	layoutDate     = "2006-01-02"
	layoutDateTime = "2006-01-02 15:04:05"
)

var wib = time.FixedZone("WIB", 7*3600)

// str: string dirapikan; kosong → nil (kolom nullable).
func str(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.Join(strings.Fields(*p), " ")
	if v == "" {
		return nil
	}
	return &v
}

func val(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func fmtTime(t *time.Time, layout string) *string {
	if t == nil {
		return nil
	}
	v := t.Format(layout)
	return &v
}

func ctxUser(ctx context.Context) *User {
	u, _ := ctx.Value(userKey{}).(*User)
	return u
}
