package klinik

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// Pasien: satu baris patients dengan nama field seperti Laravel (data_pasiens).
// Tlp hanya diisi untuk admin (Laravel: @role('admin')).
type Pasien struct {
	ID                uuid.UUID `json:"id"`
	Nomor             *int32    `json:"nomor"`
	Nama              string    `json:"nama"`
	TTL               *string   `json:"ttl"`
	Tlp               *string   `json:"tlp"`
	Alamat            *string   `json:"alamat"`
	Gender            string    `json:"gender"` // "L" / "P"
	Instansi          *string   `json:"instansi"`
	Hobi              *string   `json:"hobi"`
	TB                *int16    `json:"tb"`
	BB                *float64  `json:"bb"`
	TempatLahir       *string   `json:"tempat_lahir"`
	CreatedAt         *string   `json:"created_at"`
	KunjunganTerakhir *string   `json:"kunjungan_terakhir"`
	JumlahPemeriksaan int64     `json:"jumlah_pemeriksaan"`
}

const pasienCols = `p.id, p.number, p.name, p.birth_date, p.phone, p.address, p.gender::text, p.occupation, p.hobby,
  p.height_cm, p.weight_kg::float8, p.birth_place, p.created_at,
  (SELECT max(x.record_date) FROM pemeriksaan x WHERE x.patient_id = p.id),
  (SELECT count(*) FROM pemeriksaan x WHERE x.patient_id = p.id)`

// pasienAktif: sudah punya nomor (sudah disetujui / ditambahkan staf), bukan hasil gabung, tidak dihapus.
const pasienAktif = `p.number IS NOT NULL AND p.merged_into_id IS NULL AND NOT p.is_archived`

func genderOut(g string) string {
	if g == "female" {
		return "P"
	}
	return "L"
}

func scanPasien(row pgx.Row, admin bool) (Pasien, error) {
	var p Pasien
	var ttl, last *time.Time
	var created time.Time
	var tlp *string
	var gender string
	err := row.Scan(&p.ID, &p.Nomor, &p.Nama, &ttl, &tlp, &p.Alamat, &gender, &p.Instansi, &p.Hobi,
		&p.TB, &p.BB, &p.TempatLahir, &created, &last, &p.JumlahPemeriksaan)
	if err != nil {
		return p, err
	}
	p.Gender = genderOut(gender)
	p.TTL = fmtDate(ttl)
	p.CreatedAt = fmtTime(&created)
	p.KunjunganTerakhir = fmtDate(last)
	if admin {
		p.Tlp = localPhone(tlp)
	}
	return p, nil
}

// localPhone: +62812… → 0812… (tampilan seperti data Laravel).
func localPhone(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	if strings.HasPrefix(v, "+62") {
		v = "0" + v[3:]
	}
	return &v
}

func (s *Service) loadPasien(ctx context.Context, id uuid.UUID, admin bool) (Pasien, error) {
	return scanPasien(s.d.Pool.QueryRow(ctx, `SELECT `+pasienCols+` FROM patients p WHERE p.id = $1 AND `+pasienAktif, id), admin)
}

// GET /v1/klinik/pasien?cari=&page=&per_page= — Data Pasien (Laravel /home): nomor terbesar dulu.
func (s *Service) pasienList(w http.ResponseWriter, r *http.Request) {
	admin := isAdmin(r.Context())
	q := r.URL.Query()
	page, per := paging(r, 30)
	where, args := pasienAktif, []any{}
	if cari := strings.TrimSpace(q.Get("cari")); cari != "" {
		args = append(args, "%"+strings.ToLower(cari)+"%", strings.TrimPrefix(cari, "#"))
		cond := `lower(p.name) LIKE $1 OR lower(coalesce(p.address, '')) LIKE $1 OR p.number::text = $2`
		if admin {
			if ph, okPh := phone.Normalize(cari); okPh && ph != "" {
				args = append(args, ph)
				cond += fmt.Sprintf(` OR p.phone = $%d`, len(args))
			}
		}
		where += ` AND (` + cond + `)`
	}
	var total int64
	if err := s.d.Pool.QueryRow(r.Context(), `SELECT count(*) FROM patients p WHERE `+where, args...).Scan(&total); err != nil {
		apperr.Write(w, r, err)
		return
	}
	n := len(args)
	rows, err := s.d.Pool.Query(r.Context(), fmt.Sprintf(`SELECT %s FROM patients p WHERE %s ORDER BY p.number DESC LIMIT $%d OFFSET $%d`,
		pasienCols, where, n+1, n+2), append(args, per, (page-1)*per)...)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	out := []Pasien{}
	for rows.Next() {
		p, err := scanPasien(rows, admin)
		if err != nil {
			apperr.Write(w, r, err)
			return
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "meta": map[string]any{"page": page, "per_page": per, "total": total}})
}

// GET /v1/klinik/pasien/{id} — Detail pasien + daftar pemeriksaan.
func (s *Service) pasienDetail(w http.ResponseWriter, r *http.Request) {
	id, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	p, err := s.loadPasien(r.Context(), id, isAdmin(r.Context()))
	if err != nil {
		fail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	list, err := s.pemeriksaanOf(r.Context(), id)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, map[string]any{"pasien": p, "pemeriksaan": list})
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
}

type pasienValues struct {
	nomor             *int32
	nama, gender      string
	alamat, instansi  *string
	ttl               time.Time
	tlp               *string
	hobi, tempatLahir *string
	tb                *int16
	bb                *float64
}

// validate: aturan Laravel DataPasienController@save / @saveEditPasien
// (nama, tanggal lahir, telepon, alamat, jenis kelamin, instansi wajib; tb & bb angka).
// tlpRequired=false: terapis tidak melihat nomor HP sehingga boleh mengosongkannya saat edit (nomor lama tetap).
func (in pasienInput) validate(nomorRequired, tlpRequired bool) (pasienValues, map[string]string) {
	var v pasienValues
	f := map[string]string{}
	req := func(key string, p *string, msg string, max int) *string {
		x := clean(p)
		if x == nil {
			f[key] = msg
			return nil
		}
		if len([]rune(*x)) > max {
			f[key] = fmt.Sprintf("Maksimal %d karakter.", max)
		}
		return x
	}
	if x := req("nama", in.Nama, "Nama wajib diisi.", 100); x != nil {
		if len([]rune(*x)) < 2 {
			f["nama"] = "Nama minimal 2 huruf."
		}
		v.nama = *x
	}
	v.alamat = req("alamat", in.Alamat, "Alamat wajib diisi.", 255)
	v.instansi = req("instansi", in.Instansi, "Instansi wajib diisi.", 255)
	switch g := strings.ToUpper(val(clean(in.Gender))); {
	case g == "L" || strings.HasPrefix(g, "LAKI"):
		v.gender = "male"
	case g == "P" || strings.HasPrefix(g, "PEREMPUAN"):
		v.gender = "female"
	default:
		f["gender"] = "Pilih jenis kelamin."
	}
	if t, err := time.Parse(layoutDate, val(clean(in.TTL))); err != nil {
		f["ttl"] = "Tanggal lahir wajib diisi."
	} else if t.After(time.Now()) {
		f["ttl"] = "Tanggal lahir tidak boleh di masa depan."
	} else if t.Before(time.Now().AddDate(-120, 0, 0)) {
		f["ttl"] = "Tanggal lahir tidak valid."
	} else {
		v.ttl = t
	}
	if tlp := clean(in.Tlp.ptr()); tlp != nil {
		ph, okPh := phone.Normalize(*tlp)
		if !okPh {
			f["tlp"] = "Nomor telepon tidak valid (contoh 081234567890)."
		} else {
			v.tlp = &ph
		}
	} else if tlpRequired {
		f["tlp"] = "Nomor telepon wajib diisi."
	}
	if no := clean(in.Nomor.ptr()); no != nil {
		n, err := strconv.ParseInt(*no, 10, 32)
		if err != nil || n <= 0 {
			f["nomor"] = "Nomor pasien harus berupa angka."
		} else {
			n32 := int32(n)
			v.nomor = &n32
		}
	} else if nomorRequired {
		f["nomor"] = "Nomor pasien wajib diisi."
	}
	num := func(key string, p *flexStr, lo, hi float64) *float64 {
		x := clean(p.ptr())
		if x == nil {
			return nil
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(*x, ",", "."), 64)
		if err != nil || n < lo || n > hi {
			f[key] = fmt.Sprintf("Isi angka %.0f–%.0f.", lo, hi)
			return nil
		}
		return &n
	}
	if bb := num("bb", in.BB, 2, 300); bb != nil {
		x := float64(int(*bb*10+0.5)) / 10
		v.bb = &x
	}
	if tb := num("tb", in.TB, 50, 250); tb != nil {
		x := int16(*tb + 0.5)
		v.tb = &x
	}
	opt := func(key string, p *string) *string {
		x := clean(p)
		if x != nil && len([]rune(*x)) > 255 {
			f[key] = "Maksimal 255 karakter."
		}
		return x
	}
	v.hobi = opt("hobi", in.Hobi)
	v.tempatLahir = opt("tempat_lahir", in.TempatLahir)
	return v, f
}

// nomorErr: Laravel menolak nomor yang sudah dipakai ("Nomor Pasien N sudah ada.").
func nomorErr(n int32) error {
	msg := fmt.Sprintf("Nomor Pasien %d sudah ada.", n)
	e := apperr.New(http.StatusConflict, "conflict", msg)
	e.Fields = map[string]string{"nomor": msg}
	return e
}

// lockNomor: kunci transaksi supaya dua penambahan / persetujuan bersamaan tidak mendapat nomor yang sama.
func lockNomor(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7001)`)
	return err
}

// nomorPasien: nomor pilihan staf (dicek belum dipakai) atau nomor terbesar + 1 (Laravel: max('nomor') + 1).
func nomorPasien(ctx context.Context, tx pgx.Tx, want *int32, except uuid.UUID) (int32, error) {
	if want != nil {
		var used bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM patients WHERE number = $1 AND id <> $2)`, *want, except).Scan(&used); err != nil {
			return 0, err
		}
		if used {
			return 0, nomorErr(*want)
		}
		return *want, nil
	}
	var n int32
	err := tx.QueryRow(ctx, `SELECT coalesce(max(number), 0) + 1 FROM patients`).Scan(&n)
	return n, err
}

// POST /v1/klinik/pasien — Tambah Pasien. Nomor kosong = nomor terbesar + 1. Aplikasi lalu membuka tambah pemeriksaan.
func (s *Service) pasienCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in pasienInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate(false, true)
	if len(fields) > 0 {
		apperr.Write(w, r, apperr.Validation(fields))
		return
	}
	actor := principal.From(ctx).ID
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		if err := lockNomor(ctx, tx); err != nil {
			return err
		}
		nomor, err := nomorPasien(ctx, tx, v.nomor, uuid.Nil)
		if err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO patients (number, name, birth_date, birth_place, gender, phone, address, occupation,
			hobby, height_cm, weight_kg, created_by)
			VALUES ($1,$2,$3,$4,$5::gender,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
			nomor, v.nama, v.ttl, v.tempatLahir, v.gender, v.tlp, v.alamat, v.instansi, v.hobi, v.tb, v.bb, actor).Scan(&id)
	})
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	p, err := s.loadPasien(ctx, id, isAdmin(ctx))
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	created(w, p)
}

// PUT /v1/klinik/pasien/{id} — Edit pasien (nomor wajib). Terapis tanpa nomor HP: nomor HP lama dipertahankan.
func (s *Service) pasienUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	admin := isAdmin(ctx)
	var in pasienInput
	if !decode(w, r, &in) {
		return
	}
	v, fields := in.validate(true, admin)
	if len(fields) > 0 {
		apperr.Write(w, r, apperr.Validation(fields))
		return
	}
	err := pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		if err := lockNomor(ctx, tx); err != nil {
			return err
		}
		// Nomor tidak diubah → tidak dicek: data Laravel memang punya nomor ganda (disamakan persis, 7 Des 2026).
		var lama *int32
		if err := tx.QueryRow(ctx, `SELECT number FROM patients WHERE id = $1`, id).Scan(&lama); err != nil {
			return err
		}
		if lama == nil || *lama != *v.nomor {
			if _, err := nomorPasien(ctx, tx, v.nomor, id); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE patients p SET number=$2, name=$3, birth_date=$4, phone=coalesce($5, phone), address=$6,
			gender=$7::gender, occupation=$8, hobby=$9, height_cm=$10, weight_kg=$11, birth_place=$12,
			updated_at=now(), version=version+1
			WHERE p.id=$1 AND `+pasienAktif,
			id, *v.nomor, v.nama, v.ttl, v.tlp, v.alamat, v.gender, v.instansi, v.hobi, v.tb, v.bb, v.tempatLahir)
		if err == nil && tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	if err != nil {
		fail(w, r, err, "Data pasien tidak ditemukan.")
		return
	}
	p, err := s.loadPasien(ctx, id, admin)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, p)
}

// DELETE /v1/klinik/pasien/{id} — hapus pasien dari Data Pasien. Baris pasien diarsipkan (bukan dihapus permanen)
// karena tagihan & pembayaran pasien dari aplikasi tetap harus tercatat; pemeriksaannya ikut hilang dari daftar.
func (s *Service) pasienDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Data pasien tidak ditemukan.")
	if !okID {
		return
	}
	tag, err := s.d.Pool.Exec(ctx, `UPDATE patients p SET is_archived = true, archived_at = now(), archived_by = $2,
		updated_at = now(), version = version + 1 WHERE p.id = $1 AND `+pasienAktif, id, principal.From(ctx).ID)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		apperr.Write(w, r, apperr.NotFound("Data pasien tidak ditemukan."))
		return
	}
	ok(w, map[string]any{"deleted": true})
}
