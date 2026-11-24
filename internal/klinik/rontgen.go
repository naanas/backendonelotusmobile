package klinik

import (
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/uploads"
)

// Rontgen: foto rontgen/MRI pasien — unggahan pasien (form web / aplikasi, lampiran intake booking) dan
// unggahan terapis/admin (lampiran pasien). Isi file hanya lewat GET /v1/attachments/{id}/content
// (login staf, didekripsi server, tiap buka diaudit); tidak ada link publik yang bisa disalin.
type Rontgen struct {
	ID        uuid.UUID  `json:"id"`
	Mime      string     `json:"mime"`
	Size      int64      `json:"size_bytes"`
	BookingID *uuid.UUID `json:"booking_id"`
	Dikirim   *string    `json:"dikirim"`
	// Sumber: "pasien" (form web / aplikasi) atau "staf".
	Sumber    string  `json:"sumber"`
	Pengirim  *string `json:"pengirim"` // nama staf pengunggah
	BisaHapus bool    `json:"bisa_hapus"`
}

const rontgenSQL = `SELECT a.id, a.mime, a.size_bytes, b.id, a.created_at, a.uploaded_by_type::text, st.name
	FROM attachments a
	LEFT JOIN bookings b ON a.owner_type = 'intake' AND b.id = a.owner_id
	LEFT JOIN staff st ON a.uploaded_by_type = 'staff' AND st.id = a.uploaded_by
	WHERE a.status = 'uploaded' AND a.kind = 'xray'
	  AND ((a.owner_type = 'intake' AND b.patient_id = $1) OR (a.owner_type = 'patient' AND a.owner_id = $1))`

// GET /v1/klinik/pasien/{id}/rontgen — semua foto rontgen pasien, terbaru dulu.
func (s *Service) rontgenList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	out := []Rontgen{}
	if !principal.From(ctx).Can(principal.XrayRead) {
		ok(w, out)
		return
	}
	rows, err := s.d.Pool.Query(ctx, rontgenSQL+` ORDER BY a.created_at DESC LIMIT 100`, id)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		x, err := scanRontgen(rows)
		if err != nil {
			apperr.Write(w, r, err)
			return
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, out)
}

type scanner interface{ Scan(dest ...any) error }

func scanRontgen(row scanner) (Rontgen, error) {
	var x Rontgen
	var c time.Time
	var by string
	err := row.Scan(&x.ID, &x.Mime, &x.Size, &x.BookingID, &c, &by, &x.Pengirim)
	x.Dikirim = fmtTime(&c)
	x.Sumber = "pasien"
	if by == "staff" {
		x.Sumber, x.BisaHapus = "staf", true
	}
	return x, err
}

// PUT /v1/klinik/pasien/{id}/rontgen — terapis/admin mengunggah satu foto rontgen/MRI (isi mentah,
// Content-Type = jenis file; foto JPG/PNG/WEBP/HEIC atau PDF, maks. 8 MB — sama dengan form web).
func (s *Service) rontgenUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	if _, err := s.loadPasien(ctx, id, false); err != nil {
		fail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, uploads.IntakeMaxBytes))
	if err != nil {
		apperr.Write(w, r, apperr.Field("file", "Ukuran file maksimal 8 MB."))
		return
	}
	a, err := s.uploads.StaffPatientXray(ctx, id, r.Header.Get("Content-Type"), data)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	x, err := scanRontgen(s.d.Pool.QueryRow(ctx, rontgenSQL+` AND a.id = $2`, id, a.ID))
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	created(w, x)
}

// DELETE /v1/klinik/pasien/{id}/rontgen/{fileId} — hanya foto yang diunggah staf.
func (s *Service) rontgenDelete(w http.ResponseWriter, r *http.Request) {
	id, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	fileID, err := uuid.Parse(chi.URLParam(r, "fileId"))
	if err != nil {
		apperr.Write(w, r, apperr.NotFound("Foto tidak ditemukan."))
		return
	}
	if err := s.uploads.DeleteStaffXray(r.Context(), id, fileID); err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, map[string]any{"deleted": true})
}
