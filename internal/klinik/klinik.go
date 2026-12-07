// Package klinik: menu staf yang mengikuti sistem Laravel lama (Data Pasien, Rekap Data, Tambah Pasien, Formulir,
// Export Excel, User Management) di atas tabel aplikasi (patients, pemeriksaan, staff, bookings).
// Dua peran: admin & terapis. Bedanya sama seperti Laravel: hanya admin yang melihat nomor HP pasien
// dan membuka User Management.
package klinik

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/uploads"
)

type Service struct {
	d        *app.Deps
	bookings *bookings.Service
	uploads  *uploads.Service
}

func New(d *app.Deps, b *bookings.Service, u *uploads.Service) *Service {
	return &Service{d: d, bookings: b, uploads: u}
}

// Routes dipasang di /v1/klinik (di dalam middleware autentikasi router utama).
func (s *Service) Routes(r chi.Router) {
	r.Use(staffOnly, withETag)
	r.Get("/pasien", s.pasienList)
	r.Post("/pasien", s.pasienCreate)
	r.Get("/pasien/{id}", s.pasienDetail)
	r.Put("/pasien/{id}", s.pasienUpdate)
	r.Delete("/pasien/{id}", s.pasienDelete)
	r.Post("/pasien/{id}/pemeriksaan", s.pemeriksaanCreate)
	r.Get("/pasien/{id}/rontgen", s.rontgenList)
	r.Put("/pasien/{id}/rontgen", s.rontgenUpload)
	r.Delete("/pasien/{id}/rontgen/{fileId}", s.rontgenDelete)

	r.Get("/pemeriksaan/{id}", s.pemeriksaanGet)
	r.Put("/pemeriksaan/{id}", s.pemeriksaanUpdate)
	r.Delete("/pemeriksaan/{id}", s.pemeriksaanDelete)

	r.Get("/rekap", s.rekap)
	r.Get("/export", s.export)

	r.Get("/formulir", s.formulirList)
	r.Get("/formulir/{id}", s.formulirGet)
	r.Post("/formulir/{id}/setujui", s.formulirApprove)
	r.Post("/formulir/{id}/tolak", s.formulirReject)

	r.Get("/sesi", s.sesiList)
	r.Get("/sesi/{id}", s.sesiGet)
	r.Post("/sesi/{id}/mulai", s.sesiMulai)
	r.Post("/sesi/{id}/selesai", s.sesiSelesai)
	r.Post("/sesi/{id}/terapis", s.sesiGantiTerapis)
	r.Get("/terapis", s.terapisList)

	r.Group(func(r chi.Router) {
		r.Use(adminOnly)
		r.Get("/users", s.userList)
		r.Post("/users", s.userCreate)
		r.Delete("/users/{id}", s.userDelete)
		r.Put("/users/{id}/password", s.userPassword)
		r.Put("/users/{id}/cabang", s.userCabang)
		r.Get("/sesi/ringkasan", s.sesiRingkasan)
	})
}

// ---- akses ----

// staffOnly: token staf wajib (router utama sudah membaca token; error token disimpan di context oleh AuthErr).
func staffOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := AuthErr(r.Context()); err != nil {
			apperr.Write(w, r, err)
			return
		}
		p := principal.From(r.Context())
		if p == nil {
			apperr.Write(w, r, apperr.ErrAuthExpired)
			return
		}
		if !p.IsStaff() {
			apperr.Write(w, r, apperr.Forbidden("Menu ini khusus staf."))
			return
		}
		if p.MustChangePassword {
			apperr.Write(w, r, apperr.ErrPwChange)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(r.Context()) {
			apperr.Write(w, r, apperr.Forbidden("Hanya admin yang dapat membuka User Management."))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// AuthErr: diisi router utama (error saat membaca token) supaya modul ini tidak bergantung ke paket http.
var AuthErr = func(ctx context.Context) error { return nil }

func isAdmin(ctx context.Context) bool {
	p := principal.From(ctx)
	return p.HasRole(principal.Admin) || p.HasRole(principal.Owner)
}

// ---- respons ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func ok(w http.ResponseWriter, v any) { writeJSON(w, http.StatusOK, map[string]any{"data": v}) }
func created(w http.ResponseWriter, v any) {
	writeJSON(w, http.StatusCreated, map[string]any{"data": v})
}

// fail: pgx.ErrNoRows → 404 dengan pesan notFound; *apperr.Error apa adanya; selain itu 500.
func fail(w http.ResponseWriter, r *http.Request, err error, notFound string) {
	if errors.Is(err, pgx.ErrNoRows) {
		err = apperr.NotFound(notFound)
	}
	apperr.Write(w, r, err)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		apperr.Write(w, r, apperr.Validation(map[string]string{"_": "Format data tidak valid."}))
		return false
	}
	return true
}

func uuidParam(w http.ResponseWriter, r *http.Request, notFound string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		apperr.Write(w, r, apperr.NotFound(notFound))
		return id, false
	}
	return id, true
}

func intParam(w http.ResponseWriter, r *http.Request, notFound string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		apperr.Write(w, r, apperr.NotFound(notFound))
		return 0, false
	}
	return id, true
}

// paging: ?page= (mulai 1) & ?per_page= (1–100).
func paging(r *http.Request, def int) (page, per int) {
	page, _ = strconv.Atoi(r.URL.Query().Get("page"))
	per, _ = strconv.Atoi(r.URL.Query().Get("per_page"))
	if page < 1 {
		page = 1
	}
	if per < 1 || per > 100 {
		per = def
	}
	return page, per
}

// ---- nilai ----

const (
	layoutDate     = "2006-01-02"
	layoutDateTime = "2006-01-02 15:04:05"
)

// Jakarta: tanggal pemeriksaan & rekap per bulan dihitung dalam WIB.
var Jakarta = time.FixedZone("WIB", 7*3600)

// clean: spasi dirapikan; kosong → nil.
func clean(p *string) *string {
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

func fmtDate(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := t.Format(layoutDate)
	return &v
}

func fmtTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := t.In(Jakarta).Format(layoutDateTime)
	return &v
}

// flexStr: angka atau teks dari JSON (aplikasi kadang mengirim angka untuk nomor/tb/bb).
type flexStr struct{ v *string }

func (f *flexStr) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		f.v = &s
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	s = n.String()
	f.v = &s
	return nil
}

func (f *flexStr) ptr() *string {
	if f == nil {
		return nil
	}
	return f.v
}
