package klinik

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// Pemeriksaan: satu baris tabel pemeriksaan (dulu perawatan di Laravel). Label di aplikasi mengikuti Laravel:
// analisa = "Analisa dan Diagnosa", bagian_penenang = "Bagian yang Diberikan Penanganan",
// kesimpulan = "Kesimpulan dan Rekomendasi", hasil_rontgen = "MRI/Rontgen".
type Pemeriksaan struct {
	ID             int64      `json:"id"`
	PasienID       uuid.UUID  `json:"pasien_id"`
	TglPeriksa     *string    `json:"tgl_periksa"`
	Keluhan        *string    `json:"keluhan"`
	Penyebab       *string    `json:"penyebab"`
	LamaCedera     *string    `json:"lama_cedera"`
	Analisa        *string    `json:"analisa"`
	Treatment      *string    `json:"treatment"`
	BagianPenenang *string    `json:"bagian_penenang"`
	Kesimpulan     *string    `json:"kesimpulan"`
	Terapis        *string    `json:"terapis"`
	HasilRontgen   *string    `json:"hasil_rontgen"`
	BookingID      *uuid.UUID `json:"booking_id"`
	SesiID         *uuid.UUID `json:"sesi_id"`
	CreatedAt      *string    `json:"created_at"`
	UpdatedAt      *string    `json:"updated_at"`
}

const pemeriksaanCols = `x.id, x.patient_id, x.record_date, x.complaint, x.cause, x.injury_duration, x.analysis, x.treatment,
  x.calming_area, x.conclusion, x.therapist_name, x.xray_url, x.booking_id, x.session_id, x.created_at, x.updated_at`

func scanPemeriksaan(row pgx.Row) (Pemeriksaan, error) {
	var p Pemeriksaan
	var tgl *time.Time
	var c, u time.Time
	err := row.Scan(&p.ID, &p.PasienID, &tgl, &p.Keluhan, &p.Penyebab, &p.LamaCedera, &p.Analisa, &p.Treatment,
		&p.BagianPenenang, &p.Kesimpulan, &p.Terapis, &p.HasilRontgen, &p.BookingID, &p.SesiID, &c, &u)
	p.TglPeriksa = fmtDate(tgl)
	p.CreatedAt = fmtTime(&c)
	p.UpdatedAt = fmtTime(&u)
	return p, err
}

// pemeriksaanOf: pemeriksaan seorang pasien, terbaru dulu.
func (s *Service) pemeriksaanOf(ctx context.Context, pasienID uuid.UUID) ([]Pemeriksaan, error) {
	rows, err := s.d.Pool.Query(ctx, `SELECT `+pemeriksaanCols+` FROM pemeriksaan x WHERE x.patient_id = $1
		ORDER BY x.record_date DESC NULLS LAST, x.id DESC`, pasienID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pemeriksaan{}
	for rows.Next() {
		p, err := scanPemeriksaan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type pemeriksaanInput struct {
	Keluhan        *string    `json:"keluhan"`
	Penyebab       *string    `json:"penyebab"`
	LamaCedera     *string    `json:"lama_cedera"`
	Analisa        *string    `json:"analisa"`
	Treatment      *string    `json:"treatment"`
	BagianPenenang *string    `json:"bagian_penenang"`
	Kesimpulan     *string    `json:"kesimpulan"`
	Terapis        *string    `json:"terapis"`
	HasilRontgen   *string    `json:"hasil_rontgen"`
	TglPeriksa     *string    `json:"tgl_periksa"` // YYYY-MM-DD; kosong = hari ini (tambah) / tidak diubah (edit)
	BookingID      *uuid.UUID `json:"booking_id"`  // formulir asal (opsional)
	SesiID         *uuid.UUID `json:"sesi_id"`     // sesi asal (opsional; dari menu Sesi)
}

type pemeriksaanValues struct {
	fields [9]*string
	tgl    *time.Time
}

// Semua kolom pemeriksaan opsional (Laravel tidak memvalidasi).
func (in pemeriksaanInput) validate() (pemeriksaanValues, map[string]string) {
	var v pemeriksaanValues
	f := map[string]string{}
	keys := [9]string{"keluhan", "penyebab", "lama_cedera", "analisa", "treatment", "bagian_penenang", "kesimpulan", "terapis", "hasil_rontgen"}
	vals := [9]*string{in.Keluhan, in.Penyebab, in.LamaCedera, in.Analisa, in.Treatment, in.BagianPenenang, in.Kesimpulan, in.Terapis, in.HasilRontgen}
	for i := range keys {
		v.fields[i] = clean(vals[i])
		if v.fields[i] != nil && len([]rune(*v.fields[i])) > 5000 {
			f[keys[i]] = "Maksimal 5000 karakter."
		}
	}
	if t := clean(in.TglPeriksa); t != nil {
		d, err := time.ParseInLocation(layoutDate, *t, Jakarta)
		if err != nil {
			f["tgl_periksa"] = "Format tanggal tidak valid."
		} else if d.After(time.Now().In(Jakarta)) {
			f["tgl_periksa"] = "Tanggal pemeriksaan tidak boleh di masa depan."
		} else {
			v.tgl = &d
		}
	}
	return v, f
}

// POST /v1/klinik/pasien/{id}/pemeriksaan — Tambah Pemeriksaan.
func (s *Service) pemeriksaanCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	pasienID, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	var in pemeriksaanInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate()
	if len(fields) > 0 {
		apperr.Write(w, r, apperr.Validation(fields))
		return
	}
	if _, err := s.loadPasien(ctx, pasienID, false); err != nil {
		fail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	tgl := time.Now().In(Jakarta)
	if v.tgl != nil {
		tgl = *v.tgl
	}
	x := v.fields
	me := principal.From(ctx).ID
	var p Pemeriksaan
	err := pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		// Sesi asal: dari sesi_id, atau sesi milik booking formulir. Booking diambil dari sesi bila tidak dikirim.
		var sesi, booking *uuid.UUID
		var therapist *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT se.id, coalesce(se.booking_id, b.id), se.therapist_id
			FROM (SELECT $2::uuid AS sid, $3::uuid AS bid) i
			LEFT JOIN bookings b ON b.id = i.bid AND b.patient_id = $1
			LEFT JOIN sessions se ON se.patient_id = $1 AND se.id = coalesce(i.sid, b.session_id)`,
			pasienID, in.SesiID, in.BookingID).Scan(&sesi, &booking, &therapist)
		if err != nil {
			return err
		}
		if p, err = scanPemeriksaan(tx.QueryRow(ctx, `INSERT INTO pemeriksaan AS x (patient_id, record_date, complaint, cause,
			injury_duration, analysis, treatment, calming_area, conclusion, therapist_name, xray_url, booking_id, session_id, created_by)
			VALUES ($1, $2::date, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			RETURNING `+pemeriksaanCols,
			pasienID, tgl.Format(layoutDate), x[0], x[1], x[2], x[3], x[4], x[5], x[6], x[7], x[8], booking, sesi, me)); err != nil {
			return err
		}
		// Terapis yang menangani: terapis sesi; tanpa sesi = terapis yang mengisi (admin tidak dihitung).
		_, err = tx.Exec(ctx, `INSERT INTO pemeriksaan_terapis (pemeriksaan_id, staff_id)
			SELECT $1, s.id FROM staff s WHERE s.id = coalesce($2, (SELECT r.staff_id FROM staff_roles r
			  WHERE r.staff_id = $3 AND r.role = 'therapist' LIMIT 1))
			ON CONFLICT DO NOTHING`, p.ID, therapist, me)
		return err
	})
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	created(w, p)
}

// GET /v1/klinik/pemeriksaan/{id}
func (s *Service) pemeriksaanGet(w http.ResponseWriter, r *http.Request) {
	id, okID := intParam(w, r, "Data pemeriksaan tidak ditemukan.")
	if !okID {
		return
	}
	p, err := scanPemeriksaan(s.d.Pool.QueryRow(r.Context(), `SELECT `+pemeriksaanCols+` FROM pemeriksaan x
		JOIN patients p ON p.id = x.patient_id WHERE x.id = $1 AND `+pasienAktif, id))
	if err != nil {
		fail(w, r, err, "Data pemeriksaan tidak ditemukan.")
		return
	}
	ok(w, p)
}

// PUT /v1/klinik/pemeriksaan/{id} — Edit Pemeriksaan. tgl_periksa kosong = tanggal tidak diubah.
func (s *Service) pemeriksaanUpdate(w http.ResponseWriter, r *http.Request) {
	id, okID := intParam(w, r, "Data pemeriksaan tidak ditemukan.")
	if !okID {
		return
	}
	var in pemeriksaanInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate()
	if len(fields) > 0 {
		apperr.Write(w, r, apperr.Validation(fields))
		return
	}
	var tgl *string
	if v.tgl != nil {
		t := v.tgl.Format(layoutDate)
		tgl = &t
	}
	x := v.fields
	p, err := scanPemeriksaan(s.d.Pool.QueryRow(r.Context(), `UPDATE pemeriksaan x SET complaint=$2, cause=$3, injury_duration=$4,
		analysis=$5, treatment=$6, calming_area=$7, conclusion=$8, therapist_name=$9, xray_url=$10,
		record_date=coalesce($11::date, record_date), updated_at=now()
		WHERE x.id=$1 RETURNING `+pemeriksaanCols,
		id, x[0], x[1], x[2], x[3], x[4], x[5], x[6], x[7], x[8], tgl))
	if err != nil {
		fail(w, r, err, "Data pemeriksaan tidak ditemukan.")
		return
	}
	ok(w, p)
}

// DELETE /v1/klinik/pemeriksaan/{id}
func (s *Service) pemeriksaanDelete(w http.ResponseWriter, r *http.Request) {
	id, okID := intParam(w, r, "Data pemeriksaan tidak ditemukan.")
	if !okID {
		return
	}
	tag, err := s.d.Pool.Exec(r.Context(), `DELETE FROM pemeriksaan WHERE id = $1`, id)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		apperr.Write(w, r, apperr.NotFound("Data pemeriksaan tidak ditemukan."))
		return
	}
	ok(w, map[string]any{"deleted": true})
}
