package klinik

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/xlsx"
)

// parseBulan: "YYYY-MM" → tanggal awal bulan & awal bulan berikutnya (tanggal pemeriksaan, WIB).
func parseBulan(w http.ResponseWriter, r *http.Request) (string, string, time.Time, bool) {
	t, err := time.Parse("2006-01", r.URL.Query().Get("bulan"))
	if err != nil {
		apperr.Write(w, r, apperr.Field("bulan", "Pilih bulan (format YYYY-MM)."))
		return "", "", t, false
	}
	return t.Format(layoutDate), t.AddDate(0, 1, 0).Format(layoutDate), t, true
}

// RekapRow: kolom halaman Rekap Data Laravel (pasien.limit-pasien).
type RekapRow struct {
	PemeriksaanID  int64     `json:"pemeriksaan_id"`
	PasienID       uuid.UUID `json:"pasien_id"`
	Nomor          *int32    `json:"nomor"`
	Nama           string    `json:"nama"`
	Gender         string    `json:"gender"`
	TTL            *string   `json:"ttl"`
	Alamat         *string   `json:"alamat"`
	Keluhan        *string   `json:"keluhan"`
	Analisa        *string   `json:"analisa"`
	Treatment      *string   `json:"treatment"`
	BagianPenenang *string   `json:"bagian_penenang"`
	Terapis        *string   `json:"terapis"`
	TglPeriksa     *string   `json:"tgl_periksa"`
}

// GET /v1/klinik/rekap?bulan=YYYY-MM&page=&per_page= — Rekap Data: pemeriksaan pada bulan itu, terbaru dulu.
// meta: total pemeriksaan & jumlah pasien bulan itu (untuk ringkasan), page, per_page.
func (s *Service) rekap(w http.ResponseWriter, r *http.Request) {
	from, to, _, okB := parseBulan(w, r)
	if !okB {
		return
	}
	page, per := paging(r, 30)
	ctx := r.Context()
	const where = `FROM pemeriksaan x JOIN patients p ON p.id = x.patient_id
		WHERE x.record_date >= $1::date AND x.record_date < $2::date AND ` + pasienAktif
	var total, pasien int64
	if err := s.d.Pool.QueryRow(ctx, `SELECT count(*), count(DISTINCT x.patient_id) `+where, from, to).Scan(&total, &pasien); err != nil {
		apperr.Write(w, r, err)
		return
	}
	rows, err := s.d.Pool.Query(ctx, `SELECT x.id, p.id, p.number, p.name, p.gender::text, p.birth_date, p.address,
		x.complaint, x.analysis, x.treatment, x.calming_area, x.therapist_name, x.record_date `+where+`
		ORDER BY x.record_date DESC, x.id DESC LIMIT $3 OFFSET $4`, from, to, per, (page-1)*per)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	out := []RekapRow{}
	for rows.Next() {
		var x RekapRow
		var gender string
		var ttl, tgl *time.Time
		if err := rows.Scan(&x.PemeriksaanID, &x.PasienID, &x.Nomor, &x.Nama, &gender, &ttl, &x.Alamat, &x.Keluhan,
			&x.Analisa, &x.Treatment, &x.BagianPenenang, &x.Terapis, &tgl); err != nil {
			apperr.Write(w, r, err)
			return
		}
		x.Gender = genderOut(gender)
		x.TTL = fmtDate(ttl)
		x.TglPeriksa = fmtDate(tgl)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out,
		"meta": map[string]any{"page": page, "per_page": per, "total": total, "total_pasien": pasien}})
}

// GET /v1/klinik/export?bulan=YYYY-MM — Export Excel (Laravel PasienExport): judul & urutan kolom sama.
// Nomor telepon hanya terisi untuk admin.
func (s *Service) export(w http.ResponseWriter, r *http.Request) {
	from, to, month, okB := parseBulan(w, r)
	if !okB {
		return
	}
	admin := isAdmin(r.Context())
	rows, err := s.d.Pool.Query(r.Context(), `SELECT p.name, p.number, p.birth_date, p.phone, p.address, p.weight_kg::float8, p.height_cm,
		p.gender::text, p.occupation, p.hobby, x.complaint, x.analysis, x.treatment, x.calming_area, x.conclusion, x.therapist_name,
		x.record_date
		FROM pemeriksaan x JOIN patients p ON p.id = x.patient_id
		WHERE x.record_date >= $1::date AND x.record_date < $2::date AND `+pasienAktif+`
		ORDER BY x.record_date, x.id`, from, to)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	sheet := [][]xlsx.Cell{{"Nama", "Nomor Pasien", "Tanggal_Lahir", "Nomor_Telepon", "Alamat", "bb", "tb", "Jenis_Kelamin",
		"Instansi", "Hobi/Kegiatan", "Keluhan", "Analisa", "Treatment", "Bagian_Penanganan", "Kesimpulan", "Terapis", "Tanggal"}}
	for rows.Next() {
		var nama, gender string
		var nomor *int32
		var ttl, tgl *time.Time
		var tlp, alamat, instansi, hobi, keluhan, analisa, treatment, bagian, kesimpulan, terapis *string
		var bb *float64
		var tb *int16
		if err := rows.Scan(&nama, &nomor, &ttl, &tlp, &alamat, &bb, &tb, &gender, &instansi, &hobi, &keluhan, &analisa,
			&treatment, &bagian, &kesimpulan, &terapis, &tgl); err != nil {
			apperr.Write(w, r, err)
			return
		}
		phoneCell := ""
		if admin {
			phoneCell = val(localPhone(tlp))
		}
		var nomorCell, bbCell, tbCell xlsx.Cell
		if nomor != nil {
			nomorCell = int64(*nomor)
		}
		if bb != nil {
			bbCell = *bb
		}
		if tb != nil {
			tbCell = int64(*tb)
		}
		sheet = append(sheet, []xlsx.Cell{nama, nomorCell, val(fmtDate(ttl)), phoneCell, val(alamat), bbCell, tbCell,
			map[string]string{"L": "Laki-laki", "P": "Perempuan"}[genderOut(gender)], val(instansi), val(hobi), val(keluhan),
			val(analisa), val(treatment), val(bagian), val(kesimpulan), val(terapis), val(fmtDate(tgl))})
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	if len(sheet) == 1 {
		apperr.Write(w, r, apperr.NotFound(fmt.Sprintf("Tidak ada data pemeriksaan pasien pada bulan %02d tahun %d", month.Month(), month.Year())))
		return
	}
	file, err := xlsx.Build("Data Pasien", sheet)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	name := fmt.Sprintf("%02d-%d_data_pasien.xlsx", month.Month(), month.Year())
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(file)))
	_, _ = w.Write(file)
}
