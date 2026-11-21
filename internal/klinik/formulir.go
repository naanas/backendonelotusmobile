package klinik

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Formulir: pengganti Google Form + Google Sheet "form1" yang dibaca menu Formulir di Laravel.
// Kiriman disimpan di form_pendaftaran; "Tambah Pasien" membuat data_pasiens + baris forms (penanda sudah ditambahkan),
// persis DataPasienController@saveForm.

type FormulirRow struct {
	ID               int64   `json:"id"`
	Timestamp        string  `json:"timestamp"`
	Nama             string  `json:"nama"`
	Alamat           string  `json:"alamat"`
	TempatLahir      *string `json:"tempat_lahir"`
	TanggalLahir     string  `json:"tanggal_lahir"`
	NomorTelepon     *string `json:"nomor_telepon"` // hanya admin
	JenisKelamin     string  `json:"jenis_kelamin"`
	Instansi         *string `json:"instansi"`
	BeratBadan       *int32  `json:"berat_badan"`
	TinggiBadan      *int32  `json:"tinggi_badan"`
	Hobi             *string `json:"hobi"`
	Keluhan          *string `json:"keluhan"`
	PenyebabCedera   *string `json:"penyebab_cedera"`
	LamaCedera       *string `json:"lama_cedera"`
	Rontgen          *string `json:"rontgen"`
	SudahDitambahkan bool    `json:"sudah_ditambahkan"`
	DataPasienID     *int64  `json:"data_pasien_id"`
}

// cekForm Laravel: sudah ditambahkan bila ada baris forms dengan timestamp sama dan nama pasien sama.
const formulirCols = `f.id, f.timestamp, f.nama, f.alamat, f.tempat_lahir, f.tanggal_lahir, f.nomor_telepon, f.jenis_kelamin,
  f.instansi, f.berat_badan, f.tinggi_badan, f.hobi, f.keluhan, f.penyebab_cedera, f.lama_cedera, f.rontgen,
  (SELECT fm.data_pasien_id FROM forms fm JOIN data_pasiens p ON p.id = fm.data_pasien_id
    WHERE fm.timestamp = f.timestamp AND p.nama = f.nama ORDER BY fm.id DESC LIMIT 1)`

func scanFormulir(row pgx.Row, admin bool) (FormulirRow, error) {
	var f FormulirRow
	var lahir time.Time
	var tlp string
	err := row.Scan(&f.ID, &f.Timestamp, &f.Nama, &f.Alamat, &f.TempatLahir, &lahir, &tlp, &f.JenisKelamin, &f.Instansi,
		&f.BeratBadan, &f.TinggiBadan, &f.Hobi, &f.Keluhan, &f.PenyebabCedera, &f.LamaCedera, &f.Rontgen, &f.DataPasienID)
	f.TanggalLahir = lahir.Format(layoutDate)
	f.SudahDitambahkan = f.DataPasienID != nil
	if admin {
		f.NomorTelepon = &tlp
	}
	return f, err
}

// GET /v1/formulir — Hasil Formulir Pasien, terbaru dulu (Laravel: array_reverse sheet).
func (s *Server) handleFormulirList(w http.ResponseWriter, r *http.Request) {
	admin := ctxUser(r.Context()).IsAdmin()
	rows, err := s.db.Query(r.Context(), `SELECT `+formulirCols+` FROM form_pendaftaran f ORDER BY f.id DESC LIMIT 500`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	out := []FormulirRow{}
	for rows.Next() {
		f, err := scanFormulir(rows, admin)
		if err != nil {
			serverError(w, r, err)
			return
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, out)
}

// POST /v1/formulir/{id}/tambah-pasien — Laravel saveForm: nomor = terbesar + 1, simpan pasien & penanda forms,
// lalu aplikasi membuka Tambah Pemeriksaan yang sudah terisi keluhan, penyebab, lama cedera, dan rontgen.
func (s *Server) handleFormulirTambahPasien(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	var f FormulirRow
	var pasienID int64
	err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(7001)`); err != nil {
			return err
		}
		var err error
		f, err = scanFormulir(tx.QueryRow(r.Context(), `SELECT `+formulirCols+` FROM form_pendaftaran f WHERE f.id = $1`, id), true)
		if err != nil {
			return err
		}
		if f.SudahDitambahkan {
			return errSudah
		}
		var nomor int64
		if err := tx.QueryRow(r.Context(), `SELECT coalesce(max(nomor), 0) + 1 FROM data_pasiens`).Scan(&nomor); err != nil {
			return err
		}
		instansi := val(f.Instansi)
		if instansi == "" {
			instansi = "-"
		}
		lahir, _ := time.Parse(layoutDate, f.TanggalLahir)
		now := nowUTC()
		if err := tx.QueryRow(r.Context(), `INSERT INTO data_pasiens
			(nama, ttl, tlp, alamat, gender, instansi, nomor, hobi, tb, bb, tempat_lahir, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12) RETURNING id`,
			f.Nama, lahir, val(f.NomorTelepon), f.Alamat, f.JenisKelamin, instansi, nomor, f.Hobi, f.TinggiBadan, f.BeratBadan,
			f.TempatLahir, now).Scan(&pasienID); err != nil {
			return err
		}
		_, err = tx.Exec(r.Context(), `INSERT INTO forms (timestamp, data_pasien_id, created_at, updated_at) VALUES ($1,$2,$3,$3)`,
			f.Timestamp, pasienID, now)
		return err
	})
	if errors.Is(err, errSudah) {
		fail(w, http.StatusConflict, "Data sudah ditambahkan.")
		return
	}
	if err != nil {
		dbFail(w, r, err, "Data formulir tidak ditemukan.")
		return
	}
	created(w, map[string]any{
		"pasien_id": pasienID,
		"keluhan":   f.Keluhan,
		"penyebab":  f.PenyebabCedera,
		"lama":      f.LamaCedera,
		"rontgen":   f.Rontgen,
	})
}

var errSudah = errors.New("sudah ditambahkan")

// ---- kiriman publik (Next.js) -----------------------------------------------------

type formulirInput struct {
	Nama           *string  `json:"nama"`
	Alamat         *string  `json:"alamat"`
	TempatLahir    *string  `json:"tempat_lahir"`
	TanggalLahir   *string  `json:"tanggal_lahir"`
	NomorTelepon   *string  `json:"nomor_telepon"`
	JenisKelamin   *string  `json:"jenis_kelamin"`
	Instansi       *string  `json:"instansi"`
	BeratBadan     *flexStr `json:"berat_badan"`
	TinggiBadan    *flexStr `json:"tinggi_badan"`
	Hobi           *string  `json:"hobi"`
	Keluhan        *string  `json:"keluhan"`
	PenyebabCedera *string  `json:"penyebab_cedera"`
	LamaCedera     *string  `json:"lama_cedera"`
	Rontgen        *string  `json:"rontgen"`
	Persetujuan    bool     `json:"persetujuan"`
	Website        string   `json:"website"` // honeypot: diisi = bot
}

// POST /v1/formulir — publik. Batas 5 kiriman per IP per 10 menit.
func (s *Server) handleFormulirKirim(w http.ResponseWriter, r *http.Request) {
	var in formulirInput
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Website) != "" {
		created(w, map[string]any{"terkirim": true}) // bot: pura-pura berhasil
		return
	}
	ip := clientIP(r)
	var recent int
	if err := s.db.QueryRow(r.Context(), `SELECT count(*) FROM form_pendaftaran WHERE ip = $1 AND created_at > $2`,
		ip, nowUTC().Add(-10*time.Minute)).Scan(&recent); err != nil {
		serverError(w, r, err)
		return
	}
	if recent >= 5 {
		fail(w, http.StatusTooManyRequests, "Terlalu banyak pendaftaran dari jaringan ini. Coba lagi 10 menit lagi.")
		return
	}

	f := map[string]string{}
	text := func(key string, p *string, required bool, max int, msg string) *string {
		v := str(p)
		if v == nil {
			if required {
				f[key] = msg
			}
			return nil
		}
		if len([]rune(*v)) > max {
			f[key] = "Maksimal " + strconv.Itoa(max) + " karakter."
		}
		return v
	}
	nama := text("nama", in.Nama, true, 100, "Isi nama lengkap.")
	if nama != nil && len([]rune(*nama)) < 2 {
		f["nama"] = "Isi nama lengkap."
	}
	alamat := text("alamat", in.Alamat, true, 255, "Isi alamat.")
	tempat := text("tempat_lahir", in.TempatLahir, false, 100, "")
	instansi := text("instansi", in.Instansi, false, 100, "")
	hobi := text("hobi", in.Hobi, false, 100, "")
	keluhan := text("keluhan", in.Keluhan, true, 500, "Ceritakan keluhan atau cedera Anda.")
	penyebab := text("penyebab_cedera", in.PenyebabCedera, false, 255, "")
	lama := text("lama_cedera", in.LamaCedera, false, 100, "")
	rontgen := text("rontgen", in.Rontgen, false, 500, "")
	if rontgen != nil {
		if u, err := url.Parse(*rontgen); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			f["rontgen"] = "Link harus diawali http:// atau https://"
		}
	}
	var lahir time.Time
	if t, err := time.Parse(layoutDate, val(str(in.TanggalLahir))); err != nil {
		f["tanggal_lahir"] = "Isi tanggal lahir."
	} else if t.After(time.Now()) || t.Year() < 1900 {
		f["tanggal_lahir"] = "Tanggal lahir tidak valid."
	} else {
		lahir = t
	}
	tlp := strings.NewReplacer(" ", "", "-", "", ".", "").Replace(val(str(in.NomorTelepon)))
	tlp = strings.TrimPrefix(tlp, "+")
	if strings.HasPrefix(tlp, "62") {
		tlp = "0" + tlp[2:]
	}
	if !digitsRe.MatchString(tlp) || len(tlp) < 10 || len(tlp) > 15 {
		f["nomor_telepon"] = "Nomor HP belum lengkap — minimal 10 digit, mis. 0812 3456 7890."
	}
	var gender string
	switch g := strings.ToUpper(val(str(in.JenisKelamin))); {
	case g == "L" || strings.HasPrefix(g, "LAKI"):
		gender = "L"
	case g == "P" || strings.HasPrefix(g, "PEREMPUAN"):
		gender = "P"
	default:
		f["jenis_kelamin"] = "Pilih jenis kelamin."
	}
	num := func(key string, p *flexStr, lo, hi float64, msg string) *int32 {
		v := str(p.ptr())
		if v == nil {
			return nil
		}
		n, err := strconv.ParseFloat(strings.ReplaceAll(*v, ",", "."), 64)
		if err != nil || n < lo || n > hi {
			f[key] = msg
			return nil
		}
		i := int32(n + 0.5)
		return &i
	}
	bb := num("berat_badan", in.BeratBadan, 2, 300, "Berat badan 2–300 kg.")
	tb := num("tinggi_badan", in.TinggiBadan, 50, 250, "Tinggi badan 50–250 cm.")
	if !in.Persetujuan {
		f["persetujuan"] = "Centang persetujuan untuk melanjutkan."
	}
	if len(f) > 0 {
		failFields(w, f)
		return
	}
	now := nowUTC()
	stamp := now.In(wib).Format("02/01/2006 15:04:05") // seperti kolom Timestamp Google Sheet
	var id int64
	err := s.db.QueryRow(r.Context(), `INSERT INTO form_pendaftaran (timestamp, nama, alamat, tempat_lahir, tanggal_lahir,
		nomor_telepon, jenis_kelamin, instansi, berat_badan, tinggi_badan, hobi, keluhan, penyebab_cedera, lama_cedera, rontgen,
		persetujuan, ip, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,true,$16,$17) RETURNING id`,
		stamp, *nama, *alamat, tempat, lahir, tlp, gender, instansi, bb, tb, hobi, keluhan, penyebab, lama, rontgen, ip, now).Scan(&id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	created(w, map[string]any{"terkirim": true, "id": id})
}

// clientIP: alamat IP pengirim (middleware RealIP sudah membaca X-Forwarded-For / X-Real-IP).
func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}
