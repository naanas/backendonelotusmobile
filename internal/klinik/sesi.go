package klinik

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// Sesi = penanda terapis sedang menangani pasien yang mana, di cabang mana.
//
//	scheduled/arrived ──Mulai──▶ in_progress ──Selesai──▶ completed
//	                                   └── otomatis selesai saat durasi layanan habis (AutoStop, status_reason "auto_stop")
//
// Terapis: memulai/menyelesaikan sesinya sendiri (sesi tanpa terapis diambil saat dimulai).
// Admin: memulai sesi mana pun dengan memilih terapis, dan mengganti terapis (juga di tengah sesi bila berhalangan).
// Satu terapis hanya boleh menangani satu sesi dalam satu waktu (indeks unik sessions_one_running_per_therapist).

const sesiAutoStop = "auto_stop"

type SesiPasien struct {
	ID    uuid.UUID `json:"id"`
	Nomor *int32    `json:"nomor"`
	Nama  string    `json:"nama"`
}

type SesiRef struct {
	ID   uuid.UUID `json:"id"`
	Nama string    `json:"nama"`
}

type Sesi struct {
	ID            uuid.UUID  `json:"id"`
	Status        string     `json:"status"`
	JadwalMulai   string     `json:"jadwal_mulai"`
	JadwalSelesai string     `json:"jadwal_selesai"`
	DurasiMenit   int32      `json:"durasi_menit"`
	Mulai         *string    `json:"mulai"`
	Selesai       *string    `json:"selesai"`
	BatasSelesai  *string    `json:"batas_selesai"` // mulai + durasi: lewat dari ini sesi selesai otomatis
	Otomatis      bool       `json:"selesai_otomatis"`
	Lokasi        string     `json:"lokasi"` // clinic / home_visit
	Layanan       string     `json:"layanan"`
	Pasien        SesiPasien `json:"pasien"`
	Cabang        SesiRef    `json:"cabang"`
	Terapis       *SesiRef   `json:"terapis"`
	BookingID     *uuid.UUID `json:"booking_id"`
	PemeriksaanID *int64     `json:"pemeriksaan_id"`
}

// sesiDurasi: durasi layanan saat sesi dibuat (snapshot harga), cadangan durasi layanan sekarang.
const sesiDurasi = `coalesce((se.price_snapshot->>'duration_min')::int, sv.duration_min)`

const sesiCols = `se.id, se.status::text, se.scheduled_start, se.scheduled_end, ` + sesiDurasi + `, se.started_at, se.ended_at,
  coalesce(se.status_reason = '` + sesiAutoStop + `', false), se.location_type::text, sv.name,
  p.id, p.number, p.name, br.id, br.name, st.id, st.name, se.booking_id,
  (SELECT x.id FROM pemeriksaan x WHERE x.session_id = se.id OR (se.booking_id IS NOT NULL AND x.booking_id = se.booking_id)
   ORDER BY x.id DESC LIMIT 1)`

const sesiFrom = `FROM sessions se
  JOIN services sv ON sv.id = se.service_id
  JOIN patients p ON p.id = se.patient_id
  JOIN branches br ON br.id = se.branch_id
  LEFT JOIN staff st ON st.id = se.therapist_id`

func scanSesi(row pgx.Row) (Sesi, error) {
	var x Sesi
	var start, end time.Time
	var started, ended *time.Time
	var stID *uuid.UUID
	var stNama *string
	err := row.Scan(&x.ID, &x.Status, &start, &end, &x.DurasiMenit, &started, &ended, &x.Otomatis, &x.Lokasi, &x.Layanan,
		&x.Pasien.ID, &x.Pasien.Nomor, &x.Pasien.Nama, &x.Cabang.ID, &x.Cabang.Nama, &stID, &stNama, &x.BookingID, &x.PemeriksaanID)
	if err != nil {
		return x, err
	}
	x.JadwalMulai, x.JadwalSelesai = *fmtTime(&start), *fmtTime(&end)
	x.Mulai, x.Selesai = fmtTime(started), fmtTime(ended)
	if started != nil {
		batas := started.Add(time.Duration(x.DurasiMenit) * time.Minute)
		x.BatasSelesai = fmtTime(&batas)
	}
	if stID != nil {
		x.Terapis = &SesiRef{ID: *stID, Nama: val(stNama)}
	}
	return x, nil
}

func (s *Service) loadSesi(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id uuid.UUID) (Sesi, error) {
	return scanSesi(q.QueryRow(ctx, `SELECT `+sesiCols+` `+sesiFrom+` WHERE se.id = $1`, id))
}

// GET /v1/klinik/sesi?tanggal=YYYY-MM-DD&cabang=<id>&terapis=<id>
// Terapis: sesinya sendiri di semua cabang. Admin: semua sesi di cabang yang dipegang (filter cabang/terapis opsional).
func (s *Service) sesiList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principal.From(ctx)
	q := r.URL.Query()
	day := time.Now().In(Jakarta)
	if t := strings.TrimSpace(q.Get("tanggal")); t != "" {
		d, err := time.ParseInLocation(layoutDate, t, Jakarta)
		if err != nil {
			apperr.Write(w, r, apperr.Field("tanggal", "Format tanggal tidak valid."))
			return
		}
		day = d
	}
	from := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, Jakarta)
	args := []any{from, from.AddDate(0, 0, 1), p.BranchIDs}
	where := ` WHERE se.scheduled_start >= $1 AND se.scheduled_start < $2 AND se.branch_id = ANY($3)
	  AND se.status NOT IN ('cancelled', 'pending_confirmation')`
	if !isAdmin(ctx) {
		args = append(args, p.ID)
		where += fmt.Sprintf(` AND se.therapist_id = $%d`, len(args))
	} else if t := strings.TrimSpace(q.Get("terapis")); t != "" {
		id, err := uuid.Parse(t)
		if err != nil {
			apperr.Write(w, r, apperr.Field("terapis", "Terapis tidak dikenal."))
			return
		}
		args = append(args, id)
		where += fmt.Sprintf(` AND se.therapist_id = $%d`, len(args))
	}
	if c := strings.TrimSpace(q.Get("cabang")); c != "" {
		id, err := uuid.Parse(c)
		if err != nil {
			apperr.Write(w, r, apperr.Field("cabang", "Cabang tidak dikenal."))
			return
		}
		args = append(args, id)
		where += fmt.Sprintf(` AND se.branch_id = $%d`, len(args))
	}
	rows, err := s.d.Pool.Query(ctx, `SELECT `+sesiCols+` `+sesiFrom+where+`
		ORDER BY (se.status = 'in_progress') DESC, se.scheduled_start, p.name`, args...)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	out := []Sesi{}
	for rows.Next() {
		x, err := scanSesi(rows)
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

// GET /v1/klinik/sesi/{id}
func (s *Service) sesiGet(w http.ResponseWriter, r *http.Request) {
	id, okID := uuidParam(w, r, "Sesi tidak ditemukan.")
	if !okID {
		return
	}
	x, err := s.sesiVisible(r.Context(), id)
	if err != nil {
		fail(w, r, err, "Sesi tidak ditemukan.")
		return
	}
	ok(w, x)
}

func (s *Service) sesiVisible(ctx context.Context, id uuid.UUID) (Sesi, error) {
	x, err := s.loadSesi(ctx, s.d.Pool, id)
	if err != nil {
		return x, err
	}
	p := principal.From(ctx)
	if !p.InBranch(x.Cabang.ID) || (!isAdmin(ctx) && (x.Terapis == nil || x.Terapis.ID != p.ID)) {
		return x, apperr.NotFound("Sesi tidak ditemukan.")
	}
	return x, nil
}

// TerapisStatus: daftar terapis cabang untuk pilihan "tangani oleh" + apakah sedang menangani pasien.
type TerapisStatus struct {
	ID     uuid.UUID `json:"id"`
	Nama   string    `json:"nama"`
	Sedang *struct {
		SesiID       uuid.UUID `json:"sesi_id"`
		Pasien       string    `json:"pasien"`
		Cabang       string    `json:"cabang"`
		Mulai        string    `json:"mulai"`
		BatasSelesai string    `json:"batas_selesai"`
	} `json:"sedang"`
}

// GET /v1/klinik/terapis?cabang=<id> — terapis aktif di cabang (default: cabang aktif) + sesi yang sedang ditangani
// (di cabang mana pun).
func (s *Service) terapisList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principal.From(ctx)
	branch := p.BranchID
	if c := strings.TrimSpace(r.URL.Query().Get("cabang")); c != "" {
		id, err := uuid.Parse(c)
		if err != nil || !p.InBranch(id) {
			apperr.Write(w, r, apperr.Field("cabang", "Cabang tidak dikenal."))
			return
		}
		branch = id
	}
	rows, err := s.d.Pool.Query(ctx, `SELECT s.id, s.name, se.id, pt.name, br.name, se.started_at,
		  se.started_at + make_interval(mins => `+sesiDurasi+`)
		FROM staff s
		JOIN staff_roles r ON r.staff_id = s.id AND r.role = 'therapist' AND r.branch_id = $1
		LEFT JOIN sessions se ON se.therapist_id = s.id AND se.status = 'in_progress'
		LEFT JOIN services sv ON sv.id = se.service_id
		LEFT JOIN patients pt ON pt.id = se.patient_id
		LEFT JOIN branches br ON br.id = se.branch_id
		WHERE s.status = 'active'
		ORDER BY (se.id IS NULL) DESC, s.name`, branch)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	out := []TerapisStatus{}
	for rows.Next() {
		var t TerapisStatus
		var sid *uuid.UUID
		var pasien, cabang *string
		var mulai, batas *time.Time
		if err := rows.Scan(&t.ID, &t.Nama, &sid, &pasien, &cabang, &mulai, &batas); err != nil {
			apperr.Write(w, r, err)
			return
		}
		if sid != nil && mulai != nil && batas != nil {
			t.Sedang = &struct {
				SesiID       uuid.UUID `json:"sesi_id"`
				Pasien       string    `json:"pasien"`
				Cabang       string    `json:"cabang"`
				Mulai        string    `json:"mulai"`
				BatasSelesai string    `json:"batas_selesai"`
			}{*sid, val(pasien), val(cabang), *fmtTime(mulai), *fmtTime(batas)}
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, out)
}

type sesiTerapisInput struct {
	TerapisID *uuid.UUID `json:"terapis_id"`
}

// lockedSesi: baris sesi yang dikunci untuk diubah.
type lockedSesi struct {
	id, branch, patient uuid.UUID
	therapist           *uuid.UUID
	status              string
	start, end          time.Time
	patientName         string
}

func lockSesi(ctx context.Context, tx pgx.Tx, id uuid.UUID) (lockedSesi, error) {
	var x lockedSesi
	err := tx.QueryRow(ctx, `SELECT se.id, se.branch_id, se.patient_id, se.therapist_id, se.status::text, se.scheduled_start,
		  se.scheduled_end, p.name
		FROM sessions se JOIN patients p ON p.id = se.patient_id WHERE se.id = $1 FOR UPDATE OF se`, id).
		Scan(&x.id, &x.branch, &x.patient, &x.therapist, &x.status, &x.start, &x.end, &x.patientName)
	return x, err
}

// checkTerapis: terapis aktif di cabang sesi; bila sesi sedang berjalan, terapis tidak sedang menangani pasien lain.
func checkTerapis(ctx context.Context, tx pgx.Tx, branch, therapist uuid.UUID) (string, error) {
	var nama string
	err := tx.QueryRow(ctx, `SELECT s.name FROM staff s JOIN staff_roles r ON r.staff_id = s.id
		WHERE s.id = $1 AND r.branch_id = $2 AND r.role = 'therapist' AND s.status = 'active'`, therapist, branch).Scan(&nama)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperr.Field("terapis_id", "Terapis tidak terdaftar di cabang ini.")
	}
	return nama, err
}

// sedangMenangani: pesan bila terapis masih menangani sesi lain.
func sedangMenangani(ctx context.Context, tx pgx.Tx, therapist, exclude uuid.UUID) error {
	var pasien, cabang, nama string
	err := tx.QueryRow(ctx, `SELECT p.name, br.name, s.name FROM sessions se
		JOIN patients p ON p.id = se.patient_id JOIN branches br ON br.id = se.branch_id JOIN staff s ON s.id = se.therapist_id
		WHERE se.therapist_id = $1 AND se.status = 'in_progress' AND se.id <> $2`, therapist, exclude).Scan(&pasien, &cabang, &nama)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return apperr.Conflict("therapist_busy", fmt.Sprintf("%s masih menangani %s di %s. Selesaikan sesi itu dulu.", nama, pasien, cabang))
}

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func (s *Service) respondSesi(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	x, err := s.loadSesi(r.Context(), s.d.Pool, id)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, x)
}

// POST /v1/klinik/sesi/{id}/mulai {terapis_id?} — terapis mulai menangani pasien.
// Terapis: sesinya sendiri (sesi tanpa terapis diambil). Admin: wajib ada terapis (dari sesi atau terapis_id).
func (s *Service) sesiMulai(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principal.From(ctx)
	id, okID := uuidParam(w, r, "Sesi tidak ditemukan.")
	if !okID {
		return
	}
	var in sesiTerapisInput
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	admin := isAdmin(ctx)
	today := time.Now().In(Jakarta)
	err := s.d.Tx(ctx, func(q *db.Queries, tx pgx.Tx) error {
		x, err := lockSesi(ctx, tx, id)
		if err != nil {
			return err
		}
		if !p.InBranch(x.branch) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if x.status != "scheduled" && x.status != "arrived" {
			return apperr.Conflict("invalid_transition", statusPesan(x.status))
		}
		if d := x.start.In(Jakarta); d.Year() != today.Year() || d.YearDay() != today.YearDay() {
			return apperr.Conflict("invalid_transition", "Sesi ini dijadwalkan "+d.Format("02/01/2006")+". Hanya sesi hari ini yang bisa dimulai.")
		}
		therapist := x.therapist
		switch {
		case admin && in.TerapisID != nil:
			therapist = in.TerapisID
		case !admin && therapist == nil:
			therapist = &p.ID
		case !admin && *therapist != p.ID:
			return apperr.Forbidden("Sesi ini ditangani terapis lain. Minta admin mengganti terapis.")
		}
		if therapist == nil {
			return apperr.Field("terapis_id", "Pilih terapis yang menangani.")
		}
		if _, err := checkTerapis(ctx, tx, x.branch, *therapist); err != nil {
			return err
		}
		if err := sedangMenangani(ctx, tx, *therapist, x.id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET status = 'in_progress', therapist_id = $2, started_at = now(),
			arrived_at = coalesce(arrived_at, now()), status_reason = NULL, updated_at = now(), version = version + 1
			WHERE id = $1`, x.id, *therapist); err != nil {
			if isUniqueViolation(err) {
				return apperr.Conflict("therapist_busy", "Terapis ini masih menangani pasien lain. Selesaikan sesi itu dulu.")
			}
			return err
		}
		meta := map[string]any{"from": x.status, "to": "in_progress", "therapist_id": *therapist}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "session_status", ObjectType: "session", ObjectID: x.id.String(),
			PatientID: &x.patient, BranchID: &x.branch, Meta: meta}); err != nil {
			return err
		}
		if *therapist != p.ID {
			return notify.Staff(ctx, q, []uuid.UUID{*therapist}, notify.Message{Type: "session.assigned",
				Title: "Tangani pasien sekarang", Body: x.patientName + " · dimulai oleh admin",
				DeepLink: "onelotus://klinik/sesi/" + x.id.String(), Data: map[string]any{"session_id": x.id}})
		}
		return nil
	})
	if err != nil {
		fail(w, r, err, "Sesi tidak ditemukan.")
		return
	}
	s.respondSesi(w, r, id)
}

// POST /v1/klinik/sesi/{id}/selesai — terapis (sesinya sendiri) atau admin.
func (s *Service) sesiSelesai(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principal.From(ctx)
	id, okID := uuidParam(w, r, "Sesi tidak ditemukan.")
	if !okID {
		return
	}
	err := s.d.Tx(ctx, func(q *db.Queries, tx pgx.Tx) error {
		x, err := lockSesi(ctx, tx, id)
		if err != nil {
			return err
		}
		if !p.InBranch(x.branch) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if x.status != "in_progress" {
			return apperr.Conflict("invalid_transition", statusPesan(x.status))
		}
		if !isAdmin(ctx) && (x.therapist == nil || *x.therapist != p.ID) {
			return apperr.Forbidden("Sesi ini ditangani terapis lain.")
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET status = 'completed', ended_at = now(), updated_at = now(),
			version = version + 1 WHERE id = $1`, x.id); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "session_status", ObjectType: "session", ObjectID: x.id.String(),
			PatientID: &x.patient, BranchID: &x.branch, Meta: map[string]any{"from": "in_progress", "to": "completed"}})
	})
	if err != nil {
		fail(w, r, err, "Sesi tidak ditemukan.")
		return
	}
	s.respondSesi(w, r, id)
}

// POST /v1/klinik/sesi/{id}/terapis {terapis_id} — ganti terapis (sebelum atau di tengah sesi bila berhalangan).
// Admin: sesi mana pun. Terapis: hanya menyerahkan sesinya sendiri.
func (s *Service) sesiGantiTerapis(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "Sesi tidak ditemukan.")
	if !okID {
		return
	}
	var in sesiTerapisInput
	if !decode(w, r, &in) {
		return
	}
	if in.TerapisID == nil {
		apperr.Write(w, r, apperr.Field("terapis_id", "Pilih terapis pengganti."))
		return
	}
	if err := s.gantiTerapis(ctx, id, *in.TerapisID); err != nil {
		fail(w, r, err, "Sesi tidak ditemukan.")
		return
	}
	s.respondSesi(w, r, id)
}

func (s *Service) gantiTerapis(ctx context.Context, id, therapist uuid.UUID) error {
	p := principal.From(ctx)
	return s.d.Tx(ctx, func(q *db.Queries, tx pgx.Tx) error {
		x, err := lockSesi(ctx, tx, id)
		if err != nil {
			return err
		}
		if !p.InBranch(x.branch) {
			return apperr.NotFound("Sesi tidak ditemukan.")
		}
		if x.status != "scheduled" && x.status != "arrived" && x.status != "in_progress" {
			return apperr.Conflict("invalid_transition", statusPesan(x.status))
		}
		if !isAdmin(ctx) && (x.therapist == nil || *x.therapist != p.ID) {
			return apperr.Forbidden("Hanya admin yang bisa mengganti terapis sesi ini.")
		}
		if x.therapist != nil && *x.therapist == therapist {
			return nil
		}
		nama, err := checkTerapis(ctx, tx, x.branch, therapist)
		if err != nil {
			return err
		}
		if x.status == "in_progress" {
			if err := sedangMenangani(ctx, tx, therapist, x.id); err != nil {
				return err
			}
		} else {
			// Jadwal: terapis pengganti tidak boleh punya sesi lain yang beririsan (di cabang mana pun).
			var bentrok int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE therapist_id = $1 AND id <> $2
				AND status IN ('pending_confirmation', 'scheduled', 'arrived', 'in_progress')
				AND scheduled_start < $4 AND scheduled_end > $3`, therapist, x.id, x.start, x.end).Scan(&bentrok); err != nil {
				return err
			}
			if bentrok > 0 {
				return apperr.Conflict("slot_unavailable", nama+" sudah ada jadwal lain di jam ini.")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET therapist_id = $2, updated_at = now(), version = version + 1
			WHERE id = $1`, x.id, therapist); err != nil {
			if isUniqueViolation(err) {
				return apperr.Conflict("therapist_busy", nama+" masih menangani pasien lain.")
			}
			return err
		}
		meta := map[string]any{"to": therapist, "status": x.status}
		if x.therapist != nil {
			meta["from"] = *x.therapist
		}
		if err := app.Audit(ctx, q, app.AuditEntry{Action: "session_reassign", ObjectType: "session", ObjectID: x.id.String(),
			PatientID: &x.patient, BranchID: &x.branch, Meta: meta}); err != nil {
			return err
		}
		if therapist == p.ID {
			return nil
		}
		body := x.patientName + " · " + x.start.In(Jakarta).Format("02/01 15:04")
		if x.status == "in_progress" {
			body = x.patientName + " · lanjutkan sesi yang sedang berjalan"
		}
		return notify.Staff(ctx, q, []uuid.UUID{therapist}, notify.Message{Type: "session.assigned",
			Title: "Kamu ditugaskan menangani pasien", Body: body,
			DeepLink: "onelotus://klinik/sesi/" + x.id.String(), Data: map[string]any{"session_id": x.id}})
	})
}

func statusPesan(status string) string {
	switch status {
	case "in_progress":
		return "Sesi ini sedang berjalan."
	case "completed":
		return "Sesi ini sudah selesai."
	case "cancelled":
		return "Sesi ini sudah dibatalkan."
	case "no_show":
		return "Pasien ditandai tidak datang."
	case "pending_confirmation":
		return "Sesi ini belum dikonfirmasi."
	}
	return "Status sesi tidak memungkinkan aksi ini."
}

// AutoStop: sesi yang berjalan melewati durasi layanannya diselesaikan otomatis (job tiap menit).
// Jam selesai dicatat = mulai + durasi (bukan saat job berjalan).
func (s *Service) AutoStop(ctx context.Context) error {
	rows, err := s.d.Pool.Query(ctx, `UPDATE sessions se SET status = 'completed',
		  ended_at = se.started_at + make_interval(mins => `+sesiDurasi+`),
		  status_reason = '`+sesiAutoStop+`', updated_at = now(), version = se.version + 1
		FROM services sv
		WHERE sv.id = se.service_id AND se.status = 'in_progress' AND se.started_at IS NOT NULL
		  AND se.started_at + make_interval(mins => `+sesiDurasi+`) <= now()
		RETURNING se.id, se.therapist_id, se.patient_id, se.branch_id,
		  (SELECT name FROM patients WHERE id = se.patient_id)`)
	if err != nil {
		return err
	}
	type done struct {
		id, patient, branch uuid.UUID
		therapist           *uuid.UUID
		pasien              string
	}
	var list []done
	for rows.Next() {
		var d done
		if err := rows.Scan(&d.id, &d.therapist, &d.patient, &d.branch, &d.pasien); err != nil {
			rows.Close()
			return err
		}
		list = append(list, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range list {
		err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
			if err := app.Audit(ctx, q, app.AuditEntry{Action: "session_status", ObjectType: "session", ObjectID: d.id.String(),
				PatientID: &d.patient, BranchID: &d.branch,
				Meta: map[string]any{"from": "in_progress", "to": "completed", "reason": sesiAutoStop}}); err != nil {
				return err
			}
			if d.therapist == nil {
				return nil
			}
			return notify.Staff(ctx, q, []uuid.UUID{*d.therapist}, notify.Message{Type: "session.auto_stopped",
				Title: "Sesi selesai otomatis", Body: d.pasien + " · durasi layanan sudah habis",
				DeepLink: "onelotus://klinik/sesi/" + d.id.String(), Data: map[string]any{"session_id": d.id}})
		})
		if err != nil {
			slog.Warn("catat sesi selesai otomatis gagal", "session", d.id, "err", err)
		}
	}
	return nil
}
