package klinik

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/onelotuspt/api/internal/platform/phone"
)

// Pencarian Data Pasien otomatis: satu kolom cari, tanpa memilih "cari berdasarkan" seperti di Laravel.
// Kolom yang dicari sama dengan pilihan Laravel: No. Pasien, Nama, Tgl. Lahir, No. HP (admin), Alamat,
// Jenis Kelamin, Tgl. Terakhir Kunjungan. Tanggal dicocokkan dengan format tampilan Laravel (dd-mm-yyyy).
//
// Beberapa kata = semua kata harus cocok (di kolom mana pun), mis. "budi batu", "ani perempuan", "wakini 1960".

var (
	reDigit      = regexp.MustCompile(`^\d+$`)
	reTanggal    = regexp.MustCompile(`^\d{1,4}([-/.]\d{1,4}){1,2}$`)
	reTahun      = regexp.MustCompile(`^(19|20)\d{2}$`)
	reLakiLaki   = regexp.MustCompile(`laki\s*-?\s*laki`)
	genderKata   = map[string]string{"l": "male", "laki": "male", "pria": "male", "cowok": "male", "p": "female", "perempuan": "female", "wanita": "female", "cewek": "female"}
	kunjunganSQL = `to_char((SELECT max(x.record_date) FROM pemeriksaan x WHERE x.patient_id = p.id), 'DD-MM-YYYY')`
)

// normalTanggal: 7/12/2026, 7.12.2026, 07-12-2026 → pola dd-mm-yyyy ("07-12-2026"); bagian 1 digit diberi nol.
func normalTanggal(t string) string {
	parts := strings.FieldsFunc(t, func(r rune) bool { return r == '-' || r == '/' || r == '.' })
	for i, p := range parts {
		if len(p) == 1 {
			parts[i] = "0" + p
		}
	}
	// yyyy-mm-dd (format ISO) → dd-mm-yyyy
	if len(parts) == 3 && len(parts[0]) == 4 {
		parts[0], parts[2] = parts[2], parts[0]
	}
	return strings.Join(parts, "-")
}

// cariPasien: kondisi SQL (alias tabel p) + argumen mulai dari $start, dan urutan relevansi.
// args[:nWhere] cukup untuk kondisi saja (query count); sisanya untuk order.
func cariPasien(cari string, admin bool, start int) (where, order string, args []any, nWhere int) {
	q := strings.ToLower(strings.TrimSpace(cari))
	q = reLakiLaki.ReplaceAllString(q, "laki")
	q = strings.TrimPrefix(q, "#")
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", start+len(args)-1)
	}
	var semua []string
	for _, t := range strings.Fields(q) {
		t = strings.Trim(t, ",;")
		if t == "" || t == "-" {
			continue
		}
		like := arg("%" + t + "%")
		or := []string{
			`lower(p.name) LIKE ` + like,
			`lower(coalesce(p.address, '')) LIKE ` + like,
		}
		if reDigit.MatchString(t) {
			or = append(or, `p.number::text LIKE `+arg(t+"%"))
		}
		if reTanggal.MatchString(t) || reTahun.MatchString(t) {
			tgl := arg("%" + normalTanggal(t) + "%")
			or = append(or, `to_char(p.birth_date, 'DD-MM-YYYY') LIKE `+tgl, kunjunganSQL+` LIKE `+tgl)
		}
		if g, ok := genderKata[t]; ok {
			or = append(or, `p.gender = `+arg(g)+`::gender`)
		}
		if admin {
			// No. HP disimpan +62…: "0812 3456" / "62812" / "812" → cari digit setelah kode negara.
			d := strings.TrimLeft(t, "+")
			if reDigit.MatchString(d) && len(d) >= 4 {
				switch {
				case strings.HasPrefix(d, "62"):
					d = d[2:]
				case strings.HasPrefix(d, "0"):
					d = d[1:]
				}
				or = append(or, `coalesce(p.phone, '') LIKE `+arg("%"+d+"%"))
			}
		}
		semua = append(semua, "("+strings.Join(or, " OR ")+")")
	}
	if len(semua) == 0 {
		return "", "", nil, 0
	}
	// No. HP lengkap dengan spasi/strip (admin), mis. "0812 3456 7890".
	if admin {
		if ph, ok := normalHP(cari); ok {
			where = "((" + strings.Join(semua, " AND ") + ") OR p.phone = " + arg(ph) + ")"
		}
	}
	if where == "" {
		where = "(" + strings.Join(semua, " AND ") + ")"
	}
	nWhere = len(args)
	// Paling relevan dulu: nomor pasien persis, nama diawali kata cari, lalu pasien terbaru.
	persis := arg(q)
	awal := arg(q + "%")
	order = fmt.Sprintf(`CASE WHEN p.number::text = %s THEN 0 WHEN lower(p.name) LIKE %s THEN 1 ELSE 2 END, `, persis, awal)
	return where, order, args, nWhere
}

// normalHP: isian yang seluruhnya nomor HP (boleh ada spasi/strip) → +62…
func normalHP(s string) (string, bool) {
	ph, ok := phone.Normalize(s)
	return ph, ok && ph != ""
}
