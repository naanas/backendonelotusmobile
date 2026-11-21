package klinik

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Pasien: baris data_pasiens. Tlp hanya diisi untuk admin (Laravel: @role('admin')).
type Pasien struct {
	ID                int64   `json:"id"`
	Nomor             int64   `json:"nomor"`
	Nama              string  `json:"nama"`
	TTL               string  `json:"ttl"`
	Tlp               *string `json:"tlp"`
	Alamat            string  `json:"alamat"`
	Agama             *string `json:"agama"`
	Gender            string  `json:"gender"`
	Instansi          string  `json:"instansi"`
	Hobi              *string `json:"hobi"`
	TB                *int32  `json:"tb"`
	BB                *int32  `json:"bb"`
	TempatLahir       *string `json:"tempat_lahir"`
	CreatedAt         *string `json:"created_at"`
	KunjunganTerakhir *string `json:"kunjungan_terakhir"`
	JumlahPemeriksaan int64   `json:"jumlah_pemeriksaan"`
}

const pasienCols = `p.id, p.nomor, p.nama, p.ttl, p.tlp, p.alamat, p.agama, p.gender, p.instansi, p.hobi, p.tb, p.bb,
  p.tempat_lahir, p.created_at,
  (SELECT max(x.created_at) FROM perawatan x WHERE x.data_pasien_id = p.id),
  (SELECT count(*) FROM perawatan x WHERE x.data_pasien_id = p.id)`

func scanPasien(row pgx.Row, admin bool) (Pasien, error) {
	var p Pasien
	var ttl time.Time
	var created, last *time.Time
	var tlp string
	err := row.Scan(&p.ID, &p.Nomor, &p.Nama, &ttl, &tlp, &p.Alamat, &p.Agama, &p.Gender, &p.Instansi, &p.Hobi,
		&p.TB, &p.BB, &p.TempatLahir, &created, &last, &p.JumlahPemeriksaan)
	if err != nil {
		return p, err
	}
	p.TTL = ttl.Format(layoutDate)
	p.CreatedAt = fmtTime(created, layoutDateTime)
	p.KunjunganTerakhir = fmtTime(last, layoutDateTime)
	if admin {
		p.Tlp = &tlp
	}
	return p, nil
}

// GET /v1/pasien?cari=&page=&per_page= — Data Pasien (Laravel /home): terbaru dulu.
func (s *Server) handlePasienList(w http.ResponseWriter, r *http.Request) {
	admin := ctxUser(r.Context()).IsAdmin()
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	if page < 1 {
		page = 1
	}
	if per < 1 || per > 100 {
		per = 30
	}
	cari := strings.TrimSpace(r.URL.Query().Get("cari"))
	where, args := "TRUE", []any{}
	if cari != "" {
		args = append(args, "%"+strings.ToLower(cari)+"%", cari)
		where = `(lower(p.nama) LIKE $1 OR lower(p.alamat) LIKE $1 OR p.nomor::text = $2`
		if admin {
			where += ` OR p.tlp LIKE $1`
		}
		where += `)`
	}
	var total int64
	if err := s.db.QueryRow(r.Context(), `SELECT count(*) FROM data_pasiens p WHERE `+where, args...).Scan(&total); err != nil {
		serverError(w, r, err)
		return
	}
	n := len(args)
	rows, err := s.db.Query(r.Context(), fmt.Sprintf(`SELECT %s FROM data_pasiens p WHERE %s ORDER BY p.id DESC LIMIT $%d OFFSET $%d`,
		pasienCols, where, n+1, n+2), append(args, per, (page-1)*per)...)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	out := []Pasien{}
	for rows.Next() {
		p, err := scanPasien(rows, admin)
		if err != nil {
			serverError(w, r, err)
			return
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "meta": map[string]any{"page": page, "per_page": per, "total": total}})
}

// GET /v1/pasien/{id} — Detail pasien + daftar pemeriksaan.
func (s *Server) handlePasienDetail(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	admin := ctxUser(r.Context()).IsAdmin()
	p, err := scanPasien(s.db.QueryRow(r.Context(), `SELECT `+pasienCols+` FROM data_pasiens p WHERE p.id = $1`, id), admin)
	if err != nil {
		dbFail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	list, err := s.perawatanOf(r.Context(), id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, map[string]any{"pasien": p, "perawatan": list})
}

type pasienInput struct {
	Nomor       *flexStr `json:"nomor"`
	Nama        *string  `json:"nama"`
	TTL         *string  `json:"ttl"`
	Tlp         *flexStr `json:"tlp"`
	Alamat      *string  `json:"alamat"`
	Gender      *string  `json:"gender"`
	Instansi    *string  `json:"instansi"`
	Hobi        *string  `json:"hobi"`
	TB          *flexStr `json:"tb"`
	BB          *flexStr `json:"bb"`
	TempatLahir *string  `json:"tempat_lahir"`
	Agama       *string  `json:"agama"`
}

type pasienValues struct {
	nomor                          *int64
	nama, alamat, gender, instansi string
	ttl                            time.Time
	tlp                            *string
	hobi, tempatLahir, agama       *string
	tb, bb                         *int32
}

var digitsRe = regexp.MustCompile(`^[0-9]+$`)

// validate: aturan Laravel DataPasienController@save / @saveEditPasien.
// tlpRequired=false: user non-admin tidak melihat nomor HP sehingga boleh mengosongkannya saat edit.
func (in pasienInput) validate(nomorRequired, tlpRequired bool) (pasienValues, map[string]string) {
	var v pasienValues
	f := map[string]string{}
	req := func(key string, p *string, msg string) string {
		x := str(p)
		if x == nil {
			f[key] = msg
			return ""
		}
		if len(*x) > 255 {
			f[key] = "Maksimal 255 karakter."
		}
		return *x
	}
	v.nama = req("nama", in.Nama, "Nama wajib diisi.")
	v.alamat = req("alamat", in.Alamat, "Alamat wajib diisi.")
	v.instansi = req("instansi", in.Instansi, "Instansi wajib diisi.")
	switch g := strings.ToUpper(val(str(in.Gender))); {
	case g == "L" || strings.HasPrefix(g, "LAKI"):
		v.gender = "L"
	case g == "P" || strings.HasPrefix(g, "PEREMPUAN"):
		v.gender = "P"
	default:
		f["gender"] = "Pilih jenis kelamin."
	}
	if t, err := time.Parse(layoutDate, val(str(in.TTL))); err != nil {
		f["ttl"] = "Tanggal lahir wajib diisi."
	} else if t.After(time.Now()) {
		f["ttl"] = "Tanggal lahir tidak boleh di masa depan."
	} else {
		v.ttl = t
	}
	if tlp := str(in.Tlp.ptr()); tlp != nil {
		clean := strings.NewReplacer(" ", "", "-", "").Replace(*tlp)
		if !digitsRe.MatchString(clean) || len(clean) > 20 {
			f["tlp"] = "Nomor telepon harus berupa angka."
		} else {
			v.tlp = &clean
		}
	} else if tlpRequired {
		f["tlp"] = "Nomor telepon wajib diisi."
	}
	if no := str(in.Nomor.ptr()); no != nil {
		n, err := strconv.ParseInt(*no, 10, 64)
		if err != nil || n <= 0 {
			f["nomor"] = "Nomor pasien harus berupa angka."
		} else {
			v.nomor = &n
		}
	} else if nomorRequired {
		f["nomor"] = "Nomor pasien wajib diisi."
	}
	num := func(key string, p *flexStr, lo, hi int) *int32 {
		x := str(p.ptr())
		if x == nil {
			return nil
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(*x, ",", "."), 64)
		if err != nil || n < float64(lo) || n > float64(hi) {
			f[key] = fmt.Sprintf("Isi angka %d–%d.", lo, hi)
			return nil
		}
		i := int32(n + 0.5)
		return &i
	}
	v.bb = num("bb", in.BB, 1, 300)
	v.tb = num("tb", in.TB, 30, 250)
	opt := func(key string, p *string) *string {
		x := str(p)
		if x != nil && len(*x) > 255 {
			f[key] = "Maksimal 255 karakter."
		}
		return x
	}
	v.hobi = opt("hobi", in.Hobi)
	v.tempatLahir = opt("tempat_lahir", in.TempatLahir)
	v.agama = opt("agama", in.Agama)
	return v, f
}

// nomorTerpakai: Laravel menolak nomor pasien yang sudah ada ("Nomor Pasien N sudah ada.").
func nomorTerpakai(ctx context.Context, q pgx.Tx, nomor, exceptID int64) (bool, error) {
	var exists bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM data_pasiens WHERE nomor = $1 AND id <> $2)`, nomor, exceptID).Scan(&exists)
	return exists, err
}

// POST /v1/pasien — Tambah Pasien. Nomor kosong = nomor terbesar + 1. Setelah ini aplikasi membuka tambah pemeriksaan.
func (s *Server) handlePasienCreate(w http.ResponseWriter, r *http.Request) {
	var in pasienInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate(false, true)
	if len(fields) > 0 {
		failFields(w, fields)
		return
	}
	var id int64
	err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		// Kunci nomor pasien supaya dua penambahan bersamaan tidak mendapat nomor yang sama.
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(7001)`); err != nil {
			return err
		}
		var nomor int64
		if v.nomor != nil {
			nomor = *v.nomor
			used, err := nomorTerpakai(r.Context(), tx, nomor, 0)
			if err != nil {
				return err
			}
			if used {
				return errNomor(nomor)
			}
		} else if err := tx.QueryRow(r.Context(), `SELECT coalesce(max(nomor), 0) + 1 FROM data_pasiens`).Scan(&nomor); err != nil {
			return err
		}
		now := nowUTC()
		return tx.QueryRow(r.Context(), `INSERT INTO data_pasiens
			(nama, ttl, tlp, alamat, agama, gender, instansi, nomor, hobi, tb, bb, tempat_lahir, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13) RETURNING id`,
			v.nama, v.ttl, val(v.tlp), v.alamat, v.agama, v.gender, v.instansi, nomor, v.hobi, v.tb, v.bb, v.tempatLahir, now).Scan(&id)
	})
	if writeNomorErr(w, err) {
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	p, err := scanPasien(s.db.QueryRow(r.Context(), `SELECT `+pasienCols+` FROM data_pasiens p WHERE p.id = $1`, id), ctxUser(r.Context()).IsAdmin())
	if err != nil {
		serverError(w, r, err)
		return
	}
	created(w, p)
}

// PUT /v1/pasien/{id} — Edit pasien (nomor wajib). Non-admin tanpa nomor HP: nomor HP lama dipertahankan.
func (s *Server) handlePasienUpdate(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	admin := ctxUser(r.Context()).IsAdmin()
	var in pasienInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate(true, admin)
	if len(fields) > 0 {
		failFields(w, fields)
		return
	}
	err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		used, err := nomorTerpakai(r.Context(), tx, *v.nomor, id)
		if err != nil {
			return err
		}
		if used {
			return errNomor(*v.nomor)
		}
		tag, err := tx.Exec(r.Context(), `UPDATE data_pasiens SET nama=$2, ttl=$3, tlp=coalesce($4, tlp), alamat=$5, gender=$6,
			instansi=$7, nomor=$8, hobi=$9, tb=$10, bb=$11, tempat_lahir=coalesce($12, tempat_lahir), agama=coalesce($13, agama),
			updated_at=$14 WHERE id=$1`,
			id, v.nama, v.ttl, v.tlp, v.alamat, v.gender, v.instansi, *v.nomor, v.hobi, v.tb, v.bb, v.tempatLahir, v.agama, nowUTC())
		if err == nil && tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	if writeNomorErr(w, err) {
		return
	}
	if err != nil {
		dbFail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	p, err := scanPasien(s.db.QueryRow(r.Context(), `SELECT `+pasienCols+` FROM data_pasiens p WHERE p.id = $1`, id), admin)
	if err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, p)
}

// DELETE /v1/pasien/{id} — hapus pasien beserta pemeriksaan & penanda formulirnya (Laravel DataPasien::boot).
func (s *Server) handlePasienDelete(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	tag, err := s.db.Exec(r.Context(), `DELETE FROM data_pasiens WHERE id = $1`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, http.StatusNotFound, "Data pasien tidak ditemukan.")
		return
	}
	ok(w, map[string]any{"deleted": true})
}

type nomorErr struct{ nomor int64 }

func (e nomorErr) Error() string { return fmt.Sprintf("Nomor Pasien %d sudah ada.", e.nomor) }
func errNomor(n int64) error     { return nomorErr{n} }

func writeNomorErr(w http.ResponseWriter, err error) bool {
	if e, isNomor := err.(nomorErr); isNomor {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]any{"message": e.Error(), "fields": map[string]string{"nomor": e.Error()}},
		})
		return true
	}
	return false
}
