package klinik

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// Ringkasan Sesi (admin): tren riwayat, terapis tersibuk, per cabang, dan pasien yang paling sering booking/datang.
//
//   - Sesi    = sesi dari aplikasi (tabel sessions), status selain dibatalkan/menunggu konfirmasi, per jadwal mulai.
//   - Kunjungan = pemeriksaan (riwayat Laravel + aplikasi), per tanggal pemeriksaan. Pemeriksaan Laravel tidak punya
//     cabang, jadi saat difilter per cabang hanya pemeriksaan yang tertaut ke sesi/booking cabang itu yang dihitung.
//   - Booking = booking yang dibuat dalam periode (semua status).

type RingkasanTren struct {
	Tanggal   string `json:"tanggal"` // awal periode (hari/minggu/bulan/tahun)
	Sesi      int64  `json:"sesi"`
	Kunjungan int64  `json:"kunjungan"`
}

type RingkasanTerapis struct {
	ID        *uuid.UUID `json:"id"`
	Nama      string     `json:"nama"`
	Sesi      int64      `json:"sesi"`
	Kunjungan int64      `json:"kunjungan"`
}

type RingkasanCabang struct {
	ID      uuid.UUID `json:"id"`
	Nama    string    `json:"nama"`
	Sesi    int64     `json:"sesi"`
	Selesai int64     `json:"selesai"`
	Booking int64     `json:"booking"`
	Pasien  int64     `json:"pasien"`
}

type RingkasanPasien struct {
	ID        uuid.UUID `json:"id"`
	Nomor     *int32    `json:"nomor"`
	Nama      string    `json:"nama"`
	Booking   int64     `json:"booking"`
	Sesi      int64     `json:"sesi"`
	Kunjungan int64     `json:"kunjungan"`
}

type Ringkasan struct {
	Dari   string `json:"dari"`
	Sampai string `json:"sampai"`
	Satuan string `json:"satuan"` // hari / minggu / bulan / tahun
	Total  struct {
		Sesi      int64 `json:"sesi"`
		Selesai   int64 `json:"selesai"`
		Kunjungan int64 `json:"kunjungan"`
		Booking   int64 `json:"booking"`
		Pasien    int64 `json:"pasien"` // pasien berbeda yang punya sesi/kunjungan
	} `json:"total"`
	Tren            []RingkasanTren    `json:"tren"`
	Terapis         []RingkasanTerapis `json:"terapis"`
	Cabang          []RingkasanCabang  `json:"cabang"`
	PasienBooking   []RingkasanPasien  `json:"pasien_booking"`
	PasienKunjungan []RingkasanPasien  `json:"pasien_kunjungan"`
}

// satuanTren: hari ≤ 31 hari, minggu ≤ ~6 bulan, bulan ≤ ~2 tahun, selebihnya tahun (bar tetap terbaca di HP).
func satuanTren(dari, sampai time.Time) (pg, nama string) {
	hari := int(sampai.Sub(dari).Hours()/24) + 1
	switch {
	case hari <= 31:
		return "day", "hari"
	case hari <= 190:
		return "week", "minggu"
	case hari <= 760:
		return "month", "bulan"
	default:
		return "year", "tahun"
	}
}

// Sumber data bersama: $1 dari (date), $2 sampai (date, inklusif), $3 cabang yang dipegang admin, $4 filter cabang (boleh null).
const ringkasanCTE = `
WITH se AS (
  SELECT se.id, se.patient_id, se.branch_id, se.therapist_id, se.status, se.booking_id,
         (se.scheduled_start AT TIME ZONE 'Asia/Jakarta')::date AS tgl
  FROM sessions se
  WHERE se.scheduled_start >= ($1::date)::timestamp AT TIME ZONE 'Asia/Jakarta'
    AND se.scheduled_start < ($2::date + 1)::timestamp AT TIME ZONE 'Asia/Jakarta'
    AND se.status NOT IN ('cancelled', 'pending_confirmation')
    AND se.branch_id = ANY($3) AND ($4::uuid IS NULL OR se.branch_id = $4)
), bk AS (
  SELECT b.id, b.patient_id, b.branch_id
  FROM bookings b
  WHERE b.created_at >= ($1::date)::timestamp AT TIME ZONE 'Asia/Jakarta'
    AND b.created_at < ($2::date + 1)::timestamp AT TIME ZONE 'Asia/Jakarta'
    AND b.patient_id IS NOT NULL
    AND b.branch_id = ANY($3) AND ($4::uuid IS NULL OR b.branch_id = $4)
), pm AS (
  SELECT x.id, x.patient_id, x.record_date AS tgl
  FROM pemeriksaan x JOIN patients p ON p.id = x.patient_id
  WHERE x.record_date BETWEEN $1::date AND $2::date
    AND p.merged_into_id IS NULL AND NOT p.is_archived
    AND ($4::uuid IS NULL OR EXISTS (
      SELECT 1 FROM sessions s2 WHERE s2.branch_id = $4 AND (s2.id = x.session_id OR (x.booking_id IS NOT NULL AND s2.booking_id = x.booking_id))))
)`

// GET /v1/klinik/sesi/ringkasan?dari=YYYY-MM-DD&sampai=YYYY-MM-DD&cabang=<id>  (admin)
func (s *Service) sesiRingkasan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	today := time.Now().In(Jakarta)
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, Jakarta)
	sampai, dari := today, today.AddDate(0, 0, -29)
	parse := func(key string, def time.Time) (time.Time, bool) {
		v := strings.TrimSpace(q.Get(key))
		if v == "" {
			return def, true
		}
		d, err := time.ParseInLocation(layoutDate, v, Jakarta)
		if err != nil {
			apperr.Write(w, r, apperr.Field(key, "Format tanggal tidak valid."))
			return d, false
		}
		return d, true
	}
	var okD bool
	if dari, okD = parse("dari", dari); !okD {
		return
	}
	if sampai, okD = parse("sampai", sampai); !okD {
		return
	}
	if dari.After(sampai) {
		apperr.Write(w, r, apperr.Field("dari", "Tanggal awal harus sebelum tanggal akhir."))
		return
	}
	var cabang *uuid.UUID
	if c := strings.TrimSpace(q.Get("cabang")); c != "" {
		id, err := uuid.Parse(c)
		if err != nil {
			apperr.Write(w, r, apperr.Field("cabang", "Cabang tidak dikenal."))
			return
		}
		cabang = &id
	}
	pg, satuan := satuanTren(dari, sampai)
	out := Ringkasan{Dari: dari.Format(layoutDate), Sampai: sampai.Format(layoutDate), Satuan: satuan}
	args := []any{out.Dari, out.Sampai, principal.From(ctx).BranchIDs, cabang}

	err := pgx.BeginTxFunc(ctx, s.d.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, ringkasanCTE+`
			SELECT (SELECT count(*) FROM se), (SELECT count(*) FROM se WHERE status = 'completed'),
			       (SELECT count(*) FROM pm), (SELECT count(*) FROM bk),
			       (SELECT count(*) FROM (SELECT patient_id FROM se UNION SELECT patient_id FROM pm) z)`, args...).
			Scan(&out.Total.Sesi, &out.Total.Selesai, &out.Total.Kunjungan, &out.Total.Booking, &out.Total.Pasien); err != nil {
			return err
		}
		var err error
		out.Tren, err = collect(ctx, tx, ringkasanCTE+`
			, b AS (SELECT generate_series(date_trunc('`+pg+`', $1::date), $2::date, interval '1 `+pg+`')::date AS awal)
			SELECT to_char(b.awal, 'YYYY-MM-DD'),
			       (SELECT count(*) FROM se WHERE date_trunc('`+pg+`', se.tgl)::date = b.awal),
			       (SELECT count(*) FROM pm WHERE date_trunc('`+pg+`', pm.tgl)::date = b.awal)
			FROM b ORDER BY b.awal`, args, func(row pgx.Rows) (RingkasanTren, error) {
			var x RingkasanTren
			return x, row.Scan(&x.Tanggal, &x.Sesi, &x.Kunjungan)
		})
		if err != nil {
			return err
		}
		// Terapis: akun staf dari sesi & tautan pemeriksaan; pemeriksaan lama tanpa tautan pakai nama terapis tertulis.
		out.Terapis, err = collect(ctx, tx, ringkasanCTE+`
			, t AS (
			  SELECT se.therapist_id AS id, NULL::text AS nama, 1 AS sesi, 0 AS kunjungan FROM se WHERE se.therapist_id IS NOT NULL
			  UNION ALL
			  SELECT pt.staff_id, NULL, 0, 1 FROM pm JOIN pemeriksaan_terapis pt ON pt.pemeriksaan_id = pm.id
			  UNION ALL
			  SELECT NULL, initcap(btrim(x.therapist_name)), 0, 1 FROM pm JOIN pemeriksaan x ON x.id = pm.id
			  WHERE NOT EXISTS (SELECT 1 FROM pemeriksaan_terapis pt WHERE pt.pemeriksaan_id = pm.id)
			    AND btrim(coalesce(x.therapist_name, '')) NOT IN ('', '-')
			)
			SELECT t.id, coalesce(st.name, t.nama), sum(t.sesi), sum(t.kunjungan)
			FROM t LEFT JOIN staff st ON st.id = t.id
			GROUP BY t.id, coalesce(st.name, t.nama)
			ORDER BY sum(t.sesi) + sum(t.kunjungan) DESC, 2 LIMIT 10`, args, func(row pgx.Rows) (RingkasanTerapis, error) {
			var x RingkasanTerapis
			return x, row.Scan(&x.ID, &x.Nama, &x.Sesi, &x.Kunjungan)
		})
		if err != nil {
			return err
		}
		out.Cabang, err = collect(ctx, tx, ringkasanCTE+`
			SELECT br.id, br.name,
			       (SELECT count(*) FROM se WHERE se.branch_id = br.id),
			       (SELECT count(*) FROM se WHERE se.branch_id = br.id AND se.status = 'completed'),
			       (SELECT count(*) FROM bk WHERE bk.branch_id = br.id),
			       (SELECT count(DISTINCT se.patient_id) FROM se WHERE se.branch_id = br.id)
			FROM branches br
			WHERE br.id = ANY($3) AND ($4::uuid IS NULL OR br.id = $4)
			ORDER BY 3 DESC, br.name`, args, func(row pgx.Rows) (RingkasanCabang, error) {
			var x RingkasanCabang
			return x, row.Scan(&x.ID, &x.Nama, &x.Sesi, &x.Selesai, &x.Booking, &x.Pasien)
		})
		if err != nil {
			return err
		}
		pasien := func(urut string) ([]RingkasanPasien, error) {
			return collect(ctx, tx, ringkasanCTE+`
				, j AS (
				  SELECT patient_id, 1 AS booking, 0 AS sesi, 0 AS kunjungan FROM bk
				  UNION ALL SELECT patient_id, 0, 1, 0 FROM se
				  UNION ALL SELECT patient_id, 0, 0, 1 FROM pm
				), g AS (SELECT patient_id, sum(booking) AS booking, sum(sesi) AS sesi, sum(kunjungan) AS kunjungan FROM j GROUP BY 1)
				SELECT p.id, p.number, p.name, g.booking, g.sesi, g.kunjungan
				FROM g JOIN patients p ON p.id = g.patient_id
				WHERE p.merged_into_id IS NULL AND NOT p.is_archived AND g.`+urut+` > 0
				ORDER BY g.`+urut+` DESC, g.kunjungan DESC, p.name LIMIT 10`, args, func(row pgx.Rows) (RingkasanPasien, error) {
				var x RingkasanPasien
				return x, row.Scan(&x.ID, &x.Nomor, &x.Nama, &x.Booking, &x.Sesi, &x.Kunjungan)
			})
		}
		if out.PasienBooking, err = pasien("booking"); err != nil {
			return err
		}
		out.PasienKunjungan, err = pasien("kunjungan")
		return err
	})
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, out)
}

func collect[T any](ctx context.Context, tx pgx.Tx, sql string, args []any, scan func(pgx.Rows) (T, error)) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		x, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
