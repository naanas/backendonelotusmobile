package klinik

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Perawatan: satu pemeriksaan (tabel perawatan Laravel). Label di aplikasi mengikuti Laravel:
// analisa = "Analisa dan Diagnosa", bagian_penenang = "Bagian yang Diberikan Penanganan",
// kesimpulan = "Kesimpulan dan Rekomendasi", hasil_rontgen = "MRI/Rontgen".
type Perawatan struct {
	ID             int64   `json:"id"`
	DataPasienID   int64   `json:"data_pasien_id"`
	Keluhan        *string `json:"keluhan"`
	Penyebab       *string `json:"penyebab"`
	LamaCedera     *string `json:"lama_cedera"`
	Analisa        *string `json:"analisa"`
	Treatment      *string `json:"treatment"`
	BagianPenenang *string `json:"bagian_penenang"`
	Kesimpulan     *string `json:"kesimpulan"`
	Terapis        *string `json:"terapis"`
	HasilRontgen   *string `json:"hasil_rontgen"`
	CreatedAt      *string `json:"created_at"`
	UpdatedAt      *string `json:"updated_at"`
}

const perawatanCols = `id, data_pasien_id, keluhan, penyebab, lama_cedera, analisa, treatment, bagian_penenang,
  kesimpulan, terapis, hasil_rontgen, created_at, updated_at`

func scanPerawatan(row pgx.Row) (Perawatan, error) {
	var p Perawatan
	var c, u *time.Time
	err := row.Scan(&p.ID, &p.DataPasienID, &p.Keluhan, &p.Penyebab, &p.LamaCedera, &p.Analisa, &p.Treatment,
		&p.BagianPenenang, &p.Kesimpulan, &p.Terapis, &p.HasilRontgen, &c, &u)
	p.CreatedAt = fmtTime(c, layoutDateTime)
	p.UpdatedAt = fmtTime(u, layoutDateTime)
	return p, err
}

// perawatanOf: pemeriksaan seorang pasien, terbaru dulu.
func (s *Server) perawatanOf(ctx context.Context, pasienID int64) ([]Perawatan, error) {
	rows, err := s.db.Query(ctx, `SELECT `+perawatanCols+` FROM perawatan WHERE data_pasien_id = $1
		ORDER BY created_at DESC NULLS LAST, id DESC`, pasienID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Perawatan{}
	for rows.Next() {
		p, err := scanPerawatan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type perawatanInput struct {
	Keluhan        *string `json:"keluhan"`
	Penyebab       *string `json:"penyebab"`
	LamaCedera     *string `json:"lama_cedera"`
	Analisa        *string `json:"analisa"`
	Treatment      *string `json:"treatment"`
	BagianPenenang *string `json:"bagian_penenang"`
	Kesimpulan     *string `json:"kesimpulan"`
	Terapis        *string `json:"terapis"`
	HasilRontgen   *string `json:"hasil_rontgen"`
	TglPeriksa     *string `json:"tgl_periksa"` // YYYY-MM-DD; kosong = sekarang
}

type perawatanValues struct {
	fields [9]*string
	tgl    *time.Time
}

// Semua kolom pemeriksaan opsional (Laravel tidak memvalidasi), dibatasi 255 karakter sesuai varchar(255).
func (in perawatanInput) validate() (perawatanValues, map[string]string) {
	var v perawatanValues
	f := map[string]string{}
	keys := [9]string{"keluhan", "penyebab", "lama_cedera", "analisa", "treatment", "bagian_penenang", "kesimpulan", "terapis", "hasil_rontgen"}
	vals := [9]*string{in.Keluhan, in.Penyebab, in.LamaCedera, in.Analisa, in.Treatment, in.BagianPenenang, in.Kesimpulan, in.Terapis, in.HasilRontgen}
	for i := range keys {
		v.fields[i] = str(vals[i])
		if v.fields[i] != nil && len(*v.fields[i]) > 255 {
			f[keys[i]] = "Maksimal 255 karakter."
		}
	}
	if t := str(in.TglPeriksa); t != nil {
		d, err := time.Parse(layoutDate, *t)
		if err != nil {
			f["tgl_periksa"] = "Format tanggal tidak valid."
		} else if d.After(time.Now().Add(24 * time.Hour)) {
			f["tgl_periksa"] = "Tanggal pemeriksaan tidak boleh di masa depan."
		} else {
			v.tgl = &d
		}
	}
	return v, f
}

// POST /v1/pasien/{id}/perawatan — Tambah Pemeriksaan.
func (s *Server) handlePerawatanCreate(w http.ResponseWriter, r *http.Request) {
	pasienID, okID := pathID(w, r)
	if !okID {
		return
	}
	var in perawatanInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate()
	if len(fields) > 0 {
		failFields(w, fields)
		return
	}
	now := nowUTC()
	createdAt := now
	if v.tgl != nil {
		createdAt = *v.tgl // Laravel: created_at = tgl_periksa
	}
	x := v.fields
	p, err := scanPerawatan(s.db.QueryRow(r.Context(), `INSERT INTO perawatan
		(data_pasien_id, keluhan, penyebab, lama_cedera, analisa, treatment, bagian_penenang, kesimpulan, terapis, hasil_rontgen,
		 created_at, updated_at)
		SELECT id, $2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12 FROM data_pasiens WHERE id = $1
		RETURNING `+perawatanCols, pasienID, x[0], x[1], x[2], x[3], x[4], x[5], x[6], x[7], x[8], createdAt, now))
	if err != nil {
		dbFail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	created(w, p)
}

// GET /v1/perawatan/{id}
func (s *Server) handlePerawatanGet(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	p, err := scanPerawatan(s.db.QueryRow(r.Context(), `SELECT `+perawatanCols+` FROM perawatan WHERE id = $1`, id))
	if err != nil {
		dbFail(w, r, err, "Data pemeriksaan tidak ditemukan.")
		return
	}
	ok(w, p)
}

// PUT /v1/perawatan/{id} — Edit Pemeriksaan. tgl_periksa kosong = tanggal tidak diubah.
func (s *Server) handlePerawatanUpdate(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	var in perawatanInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate()
	if len(fields) > 0 {
		failFields(w, fields)
		return
	}
	x := v.fields
	p, err := scanPerawatan(s.db.QueryRow(r.Context(), `UPDATE perawatan SET keluhan=$2, penyebab=$3, lama_cedera=$4, analisa=$5,
		treatment=$6, bagian_penenang=$7, kesimpulan=$8, terapis=$9, hasil_rontgen=$10, created_at=coalesce($11, created_at),
		updated_at=$12 WHERE id=$1 RETURNING `+perawatanCols,
		id, x[0], x[1], x[2], x[3], x[4], x[5], x[6], x[7], x[8], v.tgl, nowUTC()))
	if err != nil {
		dbFail(w, r, err, "Data pemeriksaan tidak ditemukan.")
		return
	}
	ok(w, p)
}

// DELETE /v1/perawatan/{id}
func (s *Server) handlePerawatanDelete(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	tag, err := s.db.Exec(r.Context(), `DELETE FROM perawatan WHERE id = $1`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, http.StatusNotFound, "Data pemeriksaan tidak ditemukan.")
		return
	}
	ok(w, map[string]any{"deleted": true})
}
