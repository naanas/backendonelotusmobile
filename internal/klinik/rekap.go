package klinik

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/onelotuspt/api/internal/platform/xlsx"
)

// parseBulan: "YYYY-MM" → awal bulan & awal bulan berikutnya (UTC, seperti whereYear/whereMonth Laravel).
func parseBulan(w http.ResponseWriter, r *http.Request) (time.Time, time.Time, bool) {
	b := r.URL.Query().Get("bulan")
	t, err := time.Parse("2006-01", b)
	if err != nil {
		failFields(w, map[string]string{"bulan": "Pilih bulan (format YYYY-MM)."})
		return t, t, false
	}
	return t, t.AddDate(0, 1, 0), true
}

// RekapRow: kolom halaman Rekap Data Laravel (pasien.limit-pasien).
type RekapRow struct {
	PerawatanID    int64   `json:"perawatan_id"`
	PasienID       int64   `json:"pasien_id"`
	Nomor          int64   `json:"nomor"`
	Nama           string  `json:"nama"`
	Gender         string  `json:"gender"`
	TTL            string  `json:"ttl"`
	Alamat         string  `json:"alamat"`
	Keluhan        *string `json:"keluhan"`
	Analisa        *string `json:"analisa"`
	Treatment      *string `json:"treatment"`
	BagianPenenang *string `json:"bagian_penenang"`
	Terapis        *string `json:"terapis"`
	CreatedAt      *string `json:"created_at"`
}

// GET /v1/rekap?bulan=YYYY-MM — Rekap Data: semua pemeriksaan pada bulan itu.
func (s *Server) handleRekap(w http.ResponseWriter, r *http.Request) {
	from, to, okB := parseBulan(w, r)
	if !okB {
		return
	}
	rows, err := s.db.Query(r.Context(), `SELECT x.id, p.id, p.nomor, p.nama, p.gender, p.ttl, p.alamat, x.keluhan, x.analisa,
		x.treatment, x.bagian_penenang, x.terapis, x.created_at
		FROM perawatan x JOIN data_pasiens p ON p.id = x.data_pasien_id
		WHERE x.created_at >= $1 AND x.created_at < $2 ORDER BY x.created_at, x.id`, from, to)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	out := []RekapRow{}
	for rows.Next() {
		var x RekapRow
		var ttl time.Time
		var c *time.Time
		if err := rows.Scan(&x.PerawatanID, &x.PasienID, &x.Nomor, &x.Nama, &x.Gender, &ttl, &x.Alamat, &x.Keluhan,
			&x.Analisa, &x.Treatment, &x.BagianPenenang, &x.Terapis, &c); err != nil {
			serverError(w, r, err)
			return
		}
		x.TTL = ttl.Format(layoutDate)
		x.CreatedAt = fmtTime(c, layoutDateTime)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, out)
}

// GET /v1/export?bulan=YYYY-MM — Export Excel (Laravel PasienExport): judul kolom & urutan sama.
// Nomor telepon hanya terisi untuk admin.
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	from, to, okB := parseBulan(w, r)
	if !okB {
		return
	}
	admin := ctxUser(r.Context()).IsAdmin()
	rows, err := s.db.Query(r.Context(), `SELECT p.nama, p.nomor, p.ttl, p.tlp, p.alamat, p.bb, p.tb, p.gender, p.instansi, p.hobi,
		x.keluhan, x.analisa, x.treatment, x.bagian_penenang, x.kesimpulan, x.terapis, x.created_at
		FROM perawatan x JOIN data_pasiens p ON p.id = x.data_pasien_id
		WHERE x.created_at >= $1 AND x.created_at < $2 ORDER BY x.created_at, x.id`, from, to)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	sheet := [][]xlsx.Cell{{"Nama", "Nomor Pasien", "Tanggal_Lahir", "Nomor_Telepon", "Alamat", "bb", "tb", "Jenis_Kelamin",
		"Instansi", "Hobi/Kegiatan", "Keluhan", "Analisa", "Treatment", "Bagian_Penanganan", "Kesimpulan", "Terapis", "Tanggal"}}
	for rows.Next() {
		var nama, tlp, alamat, gender, instansi string
		var nomor int64
		var ttl time.Time
		var bb, tb *int32
		var hobi, keluhan, analisa, treatment, bagian, kesimpulan, terapis *string
		var c *time.Time
		if err := rows.Scan(&nama, &nomor, &ttl, &tlp, &alamat, &bb, &tb, &gender, &instansi, &hobi, &keluhan, &analisa,
			&treatment, &bagian, &kesimpulan, &terapis, &c); err != nil {
			serverError(w, r, err)
			return
		}
		if !admin {
			tlp = ""
		}
		num := func(p *int32) xlsx.Cell {
			if p == nil {
				return nil
			}
			return int64(*p)
		}
		sheet = append(sheet, []xlsx.Cell{nama, nomor, ttl.Format(layoutDate), tlp, alamat, num(bb), num(tb), gender, instansi,
			val(hobi), val(keluhan), val(analisa), val(treatment), val(bagian), val(kesimpulan), val(terapis),
			val(fmtTime(c, layoutDateTime))})
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	if len(sheet) == 1 {
		fail(w, http.StatusNotFound, fmt.Sprintf("Tidak ada data pemeriksaan pasien pada bulan %02d tahun %d", from.Month(), from.Year()))
		return
	}
	file, err := xlsx.Build("Data Pasien", sheet)
	if err != nil {
		serverError(w, r, err)
		return
	}
	name := fmt.Sprintf("%02d-%d_data_pasien.xlsx", from.Month(), from.Year())
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(file)))
	_, _ = w.Write(file)
}
