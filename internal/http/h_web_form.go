package http

import (
	"encoding/json"
	"io"
	nethttp "net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
	"github.com/onelotuspt/api/internal/uploads"
	"github.com/onelotuspt/api/internal/webform"
)

// Di luar spec: formulir booking website tanpa login (pengganti Google Form). Lihat package webform.

func (s *Server) webFormReady(w nethttp.ResponseWriter, r *nethttp.Request) bool {
	if s.svc.WebForm == nil {
		apperr.Write(w, r, apperr.New(503, "unavailable", "Formulir booking belum aktif."))
		return false
	}
	return true
}

// GET /v1/public/booking-form → pengaturan form + daftar cabang.
func (s *Server) webFormInfo(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	ctx := r.Context()
	cfg, err := s.svc.WebForm.Settings(ctx)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	branches, err := s.svc.WebForm.Branches(ctx)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	var policy string
	_, _ = s.d.ConfigValue(ctx, "policy_version", &policy)
	writeData(w, map[string]any{"payment_enabled": cfg.PaymentEnabled, "branches": branches, "policy_version": policy})
}

// GET /v1/public/booking-form/products?branch_id=
func (s *Server) webFormProducts(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	branch, ok := uuidParam(w, r, r.URL.Query().Get("branch_id"), "branch_id")
	if !ok {
		return
	}
	list, err := s.svc.WebForm.Products(r.Context(), branch)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, list)
}

// GET /v1/public/booking-form/slots?branch_id=&service_id=&date=YYYY-MM-DD
func (s *Server) webFormSlots(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	q := r.URL.Query()
	branch, ok := uuidParam(w, r, q.Get("branch_id"), "branch_id")
	if !ok {
		return
	}
	service, ok := uuidParam(w, r, q.Get("service_id"), "service_id")
	if !ok {
		return
	}
	day, err := time.ParseInLocation("2006-01-02", q.Get("date"), sessions.Jakarta)
	if err != nil {
		apperr.Write(w, r, apperr.Field("date", "Tanggal tidak valid."))
		return
	}
	list, err := s.svc.WebForm.Slots(r.Context(), branch, service, day)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, list)
}

// GET /v1/public/booking-form/availability?branch_id=&service_id=&from=YYYY-MM-DD&to=YYYY-MM-DD
func (s *Server) webFormAvailability(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	q := r.URL.Query()
	branch, ok := uuidParam(w, r, q.Get("branch_id"), "branch_id")
	if !ok {
		return
	}
	service, ok := uuidParam(w, r, q.Get("service_id"), "service_id")
	if !ok {
		return
	}
	from, err1 := time.ParseInLocation("2006-01-02", q.Get("from"), sessions.Jakarta)
	to, err2 := time.ParseInLocation("2006-01-02", q.Get("to"), sessions.Jakarta)
	if err1 != nil || err2 != nil || to.Sub(from) > 42*24*time.Hour {
		apperr.Write(w, r, apperr.Field("from", "Rentang tanggal tidak valid (maks. 6 minggu)."))
		return
	}
	list, err := s.svc.WebForm.Availability(r.Context(), branch, service, from, to)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, map[string]any{"days": list, "max_days_ahead": webform.MaxDaysAhead})
}

// GET /v1/public/booking-form/payment-channels?amount= — sama dengan aplikasi pasien (biaya admin dari Dupay).
func (s *Server) webFormChannels(w nethttp.ResponseWriter, r *nethttp.Request) {
	amount, err := strconv.ParseInt(r.URL.Query().Get("amount"), 10, 64)
	if err != nil || amount < 0 {
		apperr.Write(w, r, apperr.Field("amount", "Nominal tidak valid."))
		return
	}
	out, err := s.paymentChannels(r.Context(), amount, "")
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, out)
}

type webFormBody struct {
	Name          string   `json:"name"`
	BirthPlace    *string  `json:"birth_place"`
	BirthDate     string   `json:"birth_date"`
	Gender        string   `json:"gender"`
	Phone         string   `json:"phone"`
	Address       *string  `json:"address"`
	Occupation    *string  `json:"occupation"`
	Hobby         *string  `json:"hobby"`
	HeightCm      *int     `json:"height_cm"`
	WeightKg      *float64 `json:"weight_kg"`
	Complaint     string   `json:"complaint"`
	Cause         string   `json:"cause"`
	Since         string   `json:"since"`
	XRay          string   `json:"xray"`
	Files         []string `json:"files"`
	Note          string   `json:"note"`
	BranchID      string   `json:"branch_id"`
	ServiceID     string   `json:"service_id"`
	Start         string   `json:"start"`
	Method        string   `json:"method"`
	VaBank        *string  `json:"va_bank"`
	Ewallet       *string  `json:"ewallet"`
	Consent       bool     `json:"consent"`
	PolicyVersion string   `json:"policy_version"`
	// Website: isian jebakan bot (disembunyikan di form); manusia membiarkannya kosong.
	Website string `json:"website"`
}

// POST /v1/public/booking-form
func (s *Server) webFormSubmit(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	var b webFormBody
	if err := json.NewDecoder(nethttp.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		apperr.Write(w, r, apperr.ErrBadRequest)
		return
	}
	if strings.TrimSpace(b.Website) != "" {
		apperr.Write(w, r, apperr.ErrBadRequest)
		return
	}
	in := webform.Input{Name: b.Name, BirthPlace: b.BirthPlace, Gender: b.Gender, Phone: b.Phone, Address: b.Address,
		Occupation: b.Occupation, Hobby: b.Hobby, HeightCm: b.HeightCm, WeightKg: b.WeightKg, Complaint: b.Complaint,
		Cause: b.Cause, Since: b.Since, XRay: b.XRay, Files: b.Files, Note: b.Note, Method: b.Method, VaBank: b.VaBank, Ewallet: b.Ewallet,
		Consent: b.Consent, PolicyVersion: b.PolicyVersion, IP: principal.MetaFrom(r.Context()).IP}
	if b.BirthDate != "" {
		d, err := time.ParseInLocation("2006-01-02", b.BirthDate, sessions.Jakarta)
		if err != nil {
			apperr.Write(w, r, apperr.Field("birth_date", "Tanggal lahir tidak valid."))
			return
		}
		in.BirthDate = d
	}
	in.BranchID, _ = uuid.Parse(b.BranchID)
	in.ServiceID, _ = uuid.Parse(b.ServiceID)
	if b.Start != "" {
		t, err := time.Parse(time.RFC3339, b.Start)
		if err != nil {
			apperr.Write(w, r, apperr.Field("start", "Jam tidak valid."))
			return
		}
		in.Start = t
	}
	res, err := s.svc.WebForm.Submit(r.Context(), in)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	out := map[string]any{
		"booking": map[string]any{"id": res.Booking.ID, "status": res.Booking.Status, "start": res.Booking.RequestedStart.UTC()},
	}
	if res.Invoice != nil {
		vctx := principal.With(r.Context(), &principal.Principal{Type: "patient", PatientID: &res.PatientID})
		out["invoice"] = s.invoiceOut(vctx, res.Invoice)
		out["token"] = res.Token
		if res.Pay != nil {
			out["payment"] = s.payResult(vctx, res.Pay).Payment
		}
		if res.PayError != nil {
			out["pay_error"] = apperr.From(res.PayError).Message
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(nethttp.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": out})
}

// GET /v1/public/booking-form/invoices/{id}?token= — status tagihan untuk halaman bayar.
func (s *Server) webFormInvoice(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	vctx, d, err := s.svc.WebForm.Invoice(r.Context(), id, r.URL.Query().Get("token"))
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	cfg, _ := s.svc.WebForm.Settings(r.Context())
	writeData(w, map[string]any{"invoice": s.invoiceOut(vctx, d), "payment_enabled": cfg.PaymentEnabled})
}

// POST /v1/public/booking-form/invoices/{id}/pay {token, method, va_bank, ewallet} — bayar ulang.
func (s *Server) webFormPay(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var b struct {
		Token   string  `json:"token"`
		Method  string  `json:"method"`
		VaBank  *string `json:"va_bank"`
		Ewallet *string `json:"ewallet"`
	}
	if err := json.NewDecoder(nethttp.MaxBytesReader(w, r.Body, 8<<10)).Decode(&b); err != nil {
		apperr.Write(w, r, apperr.ErrBadRequest)
		return
	}
	vctx, res, err := s.svc.WebForm.Pay(r.Context(), id, b.Token, b.Method, b.VaBank, b.Ewallet)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, s.payResult(vctx, res))
}

// GET/PUT /v1/settings/web-booking — owner: pembayaran online di form web on/off.
func (s *Server) webBookingSettings(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) || !s.webFormReady(w, r) {
		return
	}
	ctx := r.Context()
	if !principal.From(ctx).Can(principal.SettingsManage) {
		apperr.Write(w, r, apperr.Forbidden("Hanya owner yang dapat membuka pengaturan ini."))
		return
	}
	if r.Method == nethttp.MethodPut {
		var b webform.Settings
		if err := json.NewDecoder(nethttp.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
			apperr.Write(w, r, apperr.ErrBadRequest)
			return
		}
		out, err := s.svc.WebForm.SetSettings(ctx, b)
		if err != nil {
			apperr.Write(w, r, err)
			return
		}
		writeData(w, out)
		return
	}
	out, err := s.svc.WebForm.Settings(ctx)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, out)
}

// POST /v1/public/booking-form/uploads — isi file mentah (Content-Type = jenis file), maks. 8 MB.
// Disimpan terenkripsi; balasan berisi token untuk disertakan di `files` saat form dikirim.
func (s *Server) webFormUpload(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !s.webFormReady(w, r) {
		return
	}
	data, err := io.ReadAll(nethttp.MaxBytesReader(w, r.Body, uploads.IntakeMaxBytes))
	if err != nil {
		apperr.Write(w, r, apperr.Field("file", "Ukuran file maksimal 8 MB."))
		return
	}
	up, err := s.svc.WebForm.Upload(r.Context(), principal.MetaFrom(r.Context()).IP, r.Header.Get("Content-Type"), data)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(nethttp.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": up})
}

// GET /v1/bookings/{id}/attachments — rontgen yang diunggah pasien di form web (staf; perlu hak lihat rontgen).
func (s *Server) bookingAttachments(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	s.writeAttachments(w, r, func() ([]db.Attachment, error) { return s.svc.Uploads.BookingAttachments(r.Context(), id) })
}

// GET /v1/sessions/{id}/intake-attachments — rontgen form web dari booking asal sesi (terapis/front desk).
func (s *Server) sessionIntakeAttachments(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	s.writeAttachments(w, r, func() ([]db.Attachment, error) { return s.svc.Uploads.SessionIntakeAttachments(r.Context(), id) })
}

func (s *Server) writeAttachments(w nethttp.ResponseWriter, r *nethttp.Request, load func() ([]db.Attachment, error)) {
	list, err := load()
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	out := make([]api.Attachment, 0, len(list))
	for _, a := range list {
		out = append(out, attachmentOut(a))
	}
	writeData(w, out)
}

// PUT /v1/patient/intake-files — rontgen dari aplikasi pasien (isi mentah, maks. 8 MB), dienkripsi sebelum disimpan.
func (s *Server) patientIntakeUpload(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	data, err := io.ReadAll(nethttp.MaxBytesReader(w, r.Body, uploads.IntakeMaxBytes))
	if err != nil {
		apperr.Write(w, r, apperr.Field("file", "Ukuran file maksimal 8 MB."))
		return
	}
	a, err := s.svc.Uploads.PatientUpload(r.Context(), r.Header.Get("Content-Type"), data)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(nethttp.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": attachmentOut(a)})
}

// POST /v1/patient/bookings/{id}/intake-files {ids: [...]} — kaitkan rontgen yang sudah diunggah ke booking.
func (s *Server) patientAttachIntake(w nethttp.ResponseWriter, r *nethttp.Request) {
	if !signedIn(w, r) {
		return
	}
	id, ok := uuidParam(w, r, chi.URLParam(r, "id"), "id")
	if !ok {
		return
	}
	var b struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := json.NewDecoder(nethttp.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		apperr.Write(w, r, apperr.ErrBadRequest)
		return
	}
	n, err := s.svc.Uploads.ClaimPatientIntake(r.Context(), id, b.IDs)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeData(w, map[string]any{"attached": n})
}
