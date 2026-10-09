package mobile

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// querier = *pgxpool.Pool atau pgx.Tx.
type querier interface {
	execer
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Status sesi yang menempati slot terapis / ruang (sama dengan constraint di 004_mobile_flow.sql).
const activeStatuses = `('scheduled','arrived','running')`

type Room struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Capacity int    `json:"capacity"`
}

type Therapist struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Available *bool  `json:"available,omitempty"`
	Reason    string `json:"unavailable_reason,omitempty"`
}

type Slot struct {
	StartAt      time.Time `json:"start_at"`
	EndAt        time.Time `json:"end_at"`
	Available    bool      `json:"available"`
	Reason       string    `json:"unavailable_reason,omitempty"`
	TherapistIDs []string  `json:"therapist_ids"`
}

// openingHours: hari ISO ("1" = Senin … "7" = Minggu) → ["08:00","20:00"].
type openingHours map[string][2]string

// window mengembalikan jam buka–tutup cabang pada tanggal [day] (WIB); false = tutup.
func (o openingHours) window(day time.Time) (time.Time, time.Time, bool) {
	d := day.In(wib)
	wd := int(d.Weekday())
	if wd == 0 {
		wd = 7
	}
	h, ok := o[strconv.Itoa(wd)]
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	open, err1 := time.ParseInLocation("15:04", h[0], wib)
	close, err2 := time.ParseInLocation("15:04", h[1], wib)
	if err1 != nil || err2 != nil || !close.After(open) {
		return time.Time{}, time.Time{}, false
	}
	at := func(t time.Time) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), t.Hour(), t.Minute(), 0, 0, wib)
	}
	return at(open), at(close), true
}

func (s *Store) branchHours(ctx context.Context, q querier, branchID string) (openingHours, error) {
	var raw []byte
	err := q.QueryRow(ctx, `SELECT opening_hours FROM mobile.branches WHERE id = $1 AND is_active`, branchID).Scan(&raw)
	if err != nil {
		return nil, noRows(err)
	}
	var o openingHours
	return o, json.Unmarshal(raw, &o)
}

func (s *Store) rooms(ctx context.Context, branchID string) ([]Room, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, capacity FROM mobile.rooms
		WHERE branch_id = $1 AND is_active ORDER BY sort_order, name
	`, branchID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Room, error) {
		var rm Room
		return rm, r.Scan(&rm.ID, &rm.Name, &rm.Capacity)
	})
}

// roomExists: cabang tanpa daftar ruang menerima nama ruang bebas (data lama); selain itu harus terdaftar.
func (s *Store) roomExists(ctx context.Context, q querier, branchID, name string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT NOT EXISTS (SELECT 1 FROM mobile.rooms WHERE branch_id = $1 AND is_active)
		    OR EXISTS (SELECT 1 FROM mobile.rooms WHERE branch_id = $1 AND is_active AND lower(name) = lower($2))
	`, branchID, name).Scan(&ok)
	return ok, err
}

// therapists = staf aktif berperan terapis di cabang.
func (s *Store) therapists(ctx context.Context, q querier, branchID string) ([]Therapist, error) {
	rows, err := q.Query(ctx, `
		SELECT u.id::text, u.name
		FROM mobile.staff st
		JOIN mobile.staff_branches sb ON sb.user_id = st.user_id AND sb.branch_id = $1
		JOIN public.users u ON u.id = st.user_id AND u.deleted_at IS NULL
		WHERE st.is_active AND 'terapis' = ANY(st.roles)
		ORDER BY u.name
	`, branchID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Therapist, error) {
		var t Therapist
		return t, r.Scan(&t.ID, &t.Name)
	})
}

type busy struct {
	from, to time.Time
	reason   string
}

func overlaps(b busy, from, to time.Time) bool { return b.from.Before(to) && from.Before(b.to) }

// busyIntervals memuat waktu sibuk terapis dalam [from, to): sesi aktif, cuti disetujui, blok tidak
// tersedia (sekali & mingguan). [exclude] = sesi yang sedang dipindah (tidak dihitung bentrok dengan dirinya).
func (s *Store) busyIntervals(ctx context.Context, q querier, therapistIDs []int64, from, to time.Time, exclude *string) (map[string][]busy, error) {
	out := map[string][]busy{}
	add := func(id string, b busy) { out[id] = append(out[id], b) }

	rows, err := q.Query(ctx, `
		SELECT therapist_id::text, start_at, end_at, 'Penuh' FROM mobile.sessions
		WHERE therapist_id = ANY($1) AND status IN `+activeStatuses+`
		  AND start_at < $3 AND end_at > $2 AND ($4::uuid IS NULL OR id <> $4)
		UNION ALL
		SELECT therapist_id::text, starts_at, ends_at, 'Cuti' FROM mobile.leave_requests
		WHERE therapist_id = ANY($1) AND status = 'approved' AND starts_at < $3 AND ends_at > $2
		UNION ALL
		SELECT therapist_id::text, starts_at, ends_at, 'Tidak tersedia' FROM mobile.therapist_blocks
		WHERE therapist_id = ANY($1) AND kind = 'once' AND starts_at < $3 AND ends_at > $2
	`, therapistIDs, from, to, exclude)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var b busy
		if err := rows.Scan(&id, &b.from, &b.to, &b.reason); err != nil {
			rows.Close()
			return nil, err
		}
		add(id, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Blok mingguan dijabarkan per hari dalam rentang.
	rows, err = q.Query(ctx, `
		SELECT therapist_id::text, weekday, start_time::text, end_time::text FROM mobile.therapist_blocks
		WHERE therapist_id = ANY($1) AND kind = 'weekly'
	`, therapistIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, st, et string
		var wd int
		if err := rows.Scan(&id, &wd, &st, &et); err != nil {
			return nil, err
		}
		for d := dayStart(from); d.Before(to); d = d.AddDate(0, 0, 1) {
			iso := int(d.Weekday())
			if iso == 0 {
				iso = 7
			}
			if iso != wd {
				continue
			}
			b := busy{from: atClock(d, st), to: atClock(d, et), reason: "Tidak tersedia"}
			if overlaps(b, from, to) {
				add(id, b)
			}
		}
	}
	return out, rows.Err()
}

// dayStart = tengah malam WIB pada tanggal [t].
func dayStart(t time.Time) time.Time {
	d := t.In(wib)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, wib)
}

// atClock: tanggal [day] (WIB) pukul "HH:MM[:SS]".
func atClock(day time.Time, clock string) time.Time {
	t, err := time.ParseInLocation("15:04:05", clock, wib)
	if err != nil {
		t, _ = time.ParseInLocation("15:04", clock, wib)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), 0, 0, wib)
}

// roomBusy: interval ruang terpakai di cabang (sesi aktif di klinik, bukan home visit).
func (s *Store) roomBusy(ctx context.Context, q querier, branchID, room string, from, to time.Time, exclude *string) ([]busy, error) {
	rows, err := q.Query(ctx, `
		SELECT start_at, end_at FROM mobile.sessions
		WHERE branch_id = $1 AND lower(room) = lower($2) AND home_visit IS NULL AND status IN `+activeStatuses+`
		  AND start_at < $4 AND end_at > $3 AND ($5::uuid IS NULL OR id <> $5)
	`, branchID, room, from, to, exclude)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (busy, error) {
		b := busy{reason: "Ruang terpakai"}
		return b, r.Scan(&b.from, &b.to)
	})
}

type slotQuery struct {
	BranchID    string
	Day         time.Time
	DurationMin int
	StepMin     int
	TherapistID *int64
	Room        string
	Exclude     *string
	Now         time.Time
}

// slots menghitung slot dari jam operasional, durasi layanan, ketersediaan terapis & ruang (KS-06).
func (s *Store) slots(ctx context.Context, sq slotQuery) ([]Slot, error) {
	hours, err := s.branchHours(ctx, s.pool, sq.BranchID)
	if err != nil {
		return nil, err
	}
	open, close, ok := hours.window(sq.Day)
	if !ok {
		return []Slot{}, nil
	}
	ids, err := s.candidateTherapists(ctx, s.pool, sq.BranchID, sq.TherapistID)
	if err != nil {
		return nil, err
	}
	busyBy, err := s.busyIntervals(ctx, s.pool, ids, open, close, sq.Exclude)
	if err != nil {
		return nil, err
	}
	var roomBusy []busy
	if sq.Room != "" {
		if roomBusy, err = s.roomBusy(ctx, s.pool, sq.BranchID, sq.Room, open, close, sq.Exclude); err != nil {
			return nil, err
		}
	}

	dur := time.Duration(sq.DurationMin) * time.Minute
	out := []Slot{}
	for t := open; !t.Add(dur).After(close); t = t.Add(time.Duration(sq.StepMin) * time.Minute) {
		end := t.Add(dur)
		slot := Slot{StartAt: t.UTC(), EndAt: end.UTC(), TherapistIDs: []string{}}
		reason := ""
		for _, id := range ids {
			key := strconv.FormatInt(id, 10)
			free := true
			for _, b := range busyBy[key] {
				if overlaps(b, t, end) {
					free = false
					if reason == "" || b.reason == "Penuh" {
						reason = b.reason
					}
					break
				}
			}
			if free {
				slot.TherapistIDs = append(slot.TherapistIDs, key)
			}
		}
		for _, b := range roomBusy {
			if overlaps(b, t, end) {
				slot.TherapistIDs = []string{}
				reason = b.reason
				break
			}
		}
		switch {
		case t.Before(sq.Now):
			slot.Reason = "Lewat"
		case len(ids) == 0:
			slot.Reason = "Tidak ada terapis"
		case len(slot.TherapistIDs) == 0:
			slot.Reason = reason
		default:
			slot.Available = true
		}
		out = append(out, slot)
	}
	return out, nil
}

// candidateTherapists: terapis tertentu (harus terapis aktif di cabang) atau semua terapis cabang.
func (s *Store) candidateTherapists(ctx context.Context, q querier, branchID string, therapistID *int64) ([]int64, error) {
	list, err := s.therapists(ctx, q, branchID)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for _, t := range list {
		id := mustID(t.ID)
		if therapistID == nil || *therapistID == id {
			ids = append(ids, id)
		}
	}
	if therapistID != nil && len(ids) == 0 {
		return nil, &errUser{"therapist_id", "Terapis tidak bertugas di cabang ini."}
	}
	return ids, nil
}

// ---------- Buat / ubah sesi ----------

type sessionPlan struct {
	PatientID   int64
	ServiceID   string
	BranchID    string
	TherapistID *int64 // nil = siapa saja yang kosong
	StartAt     time.Time
	DurationMin int
	Room        *string
	HomeVisit   *HomeVisit
	Note        *string
	Status      string
	Source      string
	Exclude     *string // sesi yang sedang diubah
	WalkIn      bool
}

// checkPlan memeriksa jam operasional, ruang, dan ketersediaan terapis; mengisi TherapistID bila "siapa saja".
func (s *Store) checkPlan(ctx context.Context, q querier, p *sessionPlan) error {
	hours, err := s.branchHours(ctx, q, p.BranchID)
	if errors.Is(err, errNotFound) {
		return &errUser{"branch_id", "Cabang tidak ditemukan atau nonaktif."}
	}
	if err != nil {
		return err
	}
	end := p.StartAt.Add(time.Duration(p.DurationMin) * time.Minute)
	// Walk-in tetap dicatat walau melewati jam tutup (pasien sudah di klinik).
	if !p.WalkIn {
		open, close, ok := hours.window(p.StartAt)
		if !ok {
			return &errUser{"start_at", "Cabang tutup di hari itu."}
		}
		if p.StartAt.Before(open) || end.After(close) {
			return &errUser{"start_at", "Di luar jam operasional cabang (" + open.Format("15.04") + "–" + close.Format("15.04") + ")."}
		}
	}
	if p.HomeVisit == nil && p.Room != nil {
		ok, err := s.roomExists(ctx, q, p.BranchID, *p.Room)
		if err != nil {
			return err
		}
		if !ok {
			return &errUser{"room", "Ruang tidak terdaftar di cabang ini."}
		}
		rb, err := s.roomBusy(ctx, q, p.BranchID, *p.Room, p.StartAt, end, p.Exclude)
		if err != nil {
			return err
		}
		if len(rb) > 0 {
			return &errUser{"room", "Ruang ini sudah dipakai di jam tersebut."}
		}
	}

	ids, err := s.candidateTherapists(ctx, q, p.BranchID, p.TherapistID)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return &errUser{"therapist_id", "Belum ada terapis di cabang ini."}
	}
	busyBy, err := s.busyIntervals(ctx, q, ids, p.StartAt, end, p.Exclude)
	if err != nil {
		return err
	}
	free := []int64{}
	reason := ""
	for _, id := range ids {
		if b := busyBy[strconv.FormatInt(id, 10)]; len(b) > 0 {
			reason = b[0].reason
			continue
		}
		free = append(free, id)
	}
	if len(free) == 0 {
		msg := "Terapis sudah ada jadwal di jam ini. Pilih jam atau terapis lain."
		switch {
		case p.TherapistID == nil:
			msg = "Semua terapis penuh di jam ini. Pilih jam lain."
		case reason == "Cuti":
			msg = "Terapis sedang cuti di jam ini."
		case reason == "Tidak tersedia":
			msg = "Terapis menandai jam ini tidak tersedia."
		}
		return &errUser{"start_at", msg}
	}
	if p.TherapistID == nil {
		// "Siapa saja": pilih terapis dengan sesi paling sedikit hari itu agar beban merata.
		pick, err := s.leastBusy(ctx, q, free, p.StartAt)
		if err != nil {
			return err
		}
		p.TherapistID = &pick
	}
	return nil
}

func (s *Store) leastBusy(ctx context.Context, q querier, ids []int64, day time.Time) (int64, error) {
	from := dayStart(day)
	rows, err := q.Query(ctx, `
		SELECT t.id, count(s.id) FROM unnest($1::bigint[]) AS t(id)
		LEFT JOIN mobile.sessions s ON s.therapist_id = t.id AND s.status IN `+activeStatuses+`
		     AND s.start_at >= $2 AND s.start_at < $3
		GROUP BY t.id
	`, ids, from, from.AddDate(0, 0, 1))
	if err != nil {
		return 0, err
	}
	type load struct {
		id, n int64
	}
	loads, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (load, error) {
		var l load
		return l, r.Scan(&l.id, &l.n)
	})
	if err != nil {
		return 0, err
	}
	sort.Slice(loads, func(i, j int) bool {
		if loads[i].n != loads[j].n {
			return loads[i].n < loads[j].n
		}
		return loads[i].id < loads[j].id
	})
	return loads[0].id, nil
}

// serviceFor: layanan aktif yang tersedia di cabang → durasi.
func (s *Store) serviceFor(ctx context.Context, q querier, serviceID, branchID string) (int, error) {
	if !isUUID(serviceID) {
		return 0, &errUser{"service_id", "Pilih layanan."}
	}
	var dur int
	err := q.QueryRow(ctx, `
		SELECT duration_min FROM mobile.services
		WHERE id = $1 AND is_active AND (branch_id IS NULL OR branch_id = $2)
	`, serviceID, branchID).Scan(&dur)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, &errUser{"service_id", "Layanan tidak tersedia di cabang ini."}
	}
	return dur, err
}

func (s *Store) patientActive(ctx context.Context, q querier, id int64) error {
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.data_pasiens WHERE id = $1 AND deleted_at IS NULL)`, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return &errUser{"patient_id", "Pasien tidak ditemukan atau sudah diarsipkan."}
	}
	return nil
}

func slotErr(err error) error {
	switch pgConstraint(err) {
	case "sessions_no_therapist_overlap":
		return errSlotTaken
	case "sessions_no_room_overlap":
		return &errUser{"room", "Ruang ini sudah dipakai di jam tersebut."}
	case "idx_sessions_one_running":
		return errOtherRunning
	}
	return err
}

// createSession membuat jadwal (KS-06) atau walk-in (KS-01: langsung Hadir).
func (s *Store) createSession(ctx context.Context, p *sessionPlan, createdBy int64, a actor) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	if err := s.patientActive(ctx, tx, p.PatientID); err != nil {
		return "", err
	}
	dur, err := s.serviceFor(ctx, tx, p.ServiceID, p.BranchID)
	if err != nil {
		return "", err
	}
	if p.DurationMin == 0 {
		p.DurationMin = dur
	}
	if err := s.checkPlan(ctx, tx, p); err != nil {
		return "", err
	}
	hv, err := jsonOrNil(p.HomeVisit)
	if err != nil {
		return "", err
	}
	var arrived *time.Time
	if p.Status == "arrived" {
		now := time.Now()
		arrived = &now
	}
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO mobile.sessions (patient_id, therapist_id, service_id, branch_id, start_at, duration_min,
		                             status, status_at, room, home_visit, note, source, created_by, arrived_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now(), $8, $9, $10, $11, $12, $13)
		RETURNING id::text
	`, p.PatientID, *p.TherapistID, p.ServiceID, p.BranchID, p.StartAt, p.DurationMin, p.Status,
		p.Room, hv, p.Note, p.Source, createdBy, arrived).Scan(&id)
	if err != nil {
		return "", slotErr(err)
	}
	if err := audit(ctx, tx, a, "session.create", "session", id, map[string]any{
		"patient_id": p.PatientID, "therapist_id": *p.TherapistID, "start_at": p.StartAt.UTC(),
		"status": p.Status, "source": p.Source,
	}); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func jsonOrNil(v any) (*string, error) {
	if v == nil {
		return nil, nil
	}
	switch hv := v.(type) {
	case *HomeVisit:
		if hv == nil {
			return nil, nil
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	str := string(b)
	return &str, nil
}

// sessionPatch = perubahan jadwal (KS-06 ubah, KS-01 ganti terapis/ruang, KS-08 pindah).
type sessionPatch struct {
	StartAt      *time.Time
	TherapistID  *int64
	ServiceID    *string
	Room         *string
	ClearRoom    bool
	HomeVisit    *HomeVisit
	ClearHome    bool
	Note         *string
	Reason       *string
	ClearsAction bool
}

// updateSession menerapkan perubahan jadwal dengan pemeriksaan bentrok dan menyimpan jejak jadwal lama.
func (s *Store) updateSession(ctx context.Context, id string, patch *sessionPatch, by int64, a actor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var cur sessionPlan
	var status string
	var hv []byte
	var therapist int64
	err = tx.QueryRow(ctx, `
		SELECT patient_id, service_id::text, branch_id, therapist_id, start_at, duration_min, room, home_visit, note, status
		FROM mobile.sessions WHERE id = $1 FOR UPDATE
	`, id).Scan(&cur.PatientID, &cur.ServiceID, &cur.BranchID, &therapist, &cur.StartAt, &cur.DurationMin,
		&cur.Room, &hv, &cur.Note, &status)
	if err != nil {
		return noRows(err)
	}
	cur.TherapistID = &therapist
	if len(hv) > 0 && string(hv) != "null" {
		cur.HomeVisit = &HomeVisit{}
		if err := json.Unmarshal(hv, cur.HomeVisit); err != nil {
			return err
		}
	}
	before := map[string]any{
		"start_at": cur.StartAt.UTC(), "therapist_id": therapist, "service_id": cur.ServiceID,
		"room": cur.Room, "home_visit": cur.HomeVisit, "note": cur.Note,
	}

	switch status {
	case "awaiting_confirmation", "scheduled":
	case "arrived":
		// Pasien sudah di klinik: hanya terapis, ruang, dan catatan yang boleh diganti.
		if patch.StartAt != nil || patch.ServiceID != nil || patch.HomeVisit != nil || patch.ClearHome {
			return &errUser{"status", "Pasien sudah hadir; jam dan layanan tidak bisa diubah."}
		}
	default:
		return &errUser{"status", "Sesi berstatus " + statusLabels[status] + " tidak bisa diubah."}
	}

	next := cur
	next.Exclude = &id
	if patch.StartAt != nil {
		next.StartAt = *patch.StartAt
	}
	if patch.TherapistID != nil {
		next.TherapistID = patch.TherapistID
	}
	if patch.ServiceID != nil {
		dur, err := s.serviceFor(ctx, tx, *patch.ServiceID, cur.BranchID)
		if err != nil {
			return err
		}
		next.ServiceID, next.DurationMin = *patch.ServiceID, dur
	}
	if patch.ClearRoom {
		next.Room = nil
	} else if patch.Room != nil {
		next.Room = patch.Room
	}
	if patch.ClearHome {
		next.HomeVisit = nil
	} else if patch.HomeVisit != nil {
		next.HomeVisit, next.Room = patch.HomeVisit, nil
	}
	if patch.Note != nil {
		next.Note = patch.Note
	}
	// Sesi Menunggu konfirmasi belum mengunci slot; bentrok diperiksa saat diterima (status → Dijadwalkan).
	if status == "awaiting_confirmation" {
		if _, err := s.candidateTherapists(ctx, tx, cur.BranchID, next.TherapistID); err != nil {
			return err
		}
	} else if err := s.checkPlan(ctx, tx, &next); err != nil {
		return err
	}
	hvJSON, err := jsonOrNil(next.HomeVisit)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE mobile.sessions SET start_at = $2, therapist_id = $3, service_id = $4, duration_min = $5,
			room = $6, home_visit = $7, note = $8,
			needs_action = CASE WHEN $9 THEN false ELSE needs_action END, updated_at = now()
		WHERE id = $1
	`, id, next.StartAt, *next.TherapistID, next.ServiceID, next.DurationMin, next.Room, hvJSON, next.Note, patch.ClearsAction)
	if err != nil {
		return slotErr(err)
	}
	after := map[string]any{
		"start_at": next.StartAt.UTC(), "therapist_id": *next.TherapistID, "service_id": next.ServiceID,
		"room": next.Room, "home_visit": next.HomeVisit, "note": next.Note,
	}
	bj, _ := json.Marshal(before)
	aj, _ := json.Marshal(after)
	if _, err := tx.Exec(ctx, `
		INSERT INTO mobile.session_changes (session_id, changed_by, reason, before, after) VALUES ($1, $2, $3, $4, $5)
	`, id, by, patch.Reason, string(bj), string(aj)); err != nil {
		return err
	}
	if err := audit(ctx, tx, a, "session.update", "session", id, map[string]any{"before": before, "after": after, "reason": patch.Reason}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// markNeedsAction menandai sesi terdampak yang belum dapat pengganti (KS-08).
func (s *Store) markNeedsAction(ctx context.Context, id string, a actor) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mobile.sessions SET needs_action = true, updated_at = now()
		WHERE id = $1 AND status IN ('awaiting_confirmation','scheduled')
	`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return &errUser{"session_id", "Sesi ini tidak bisa dipindah lagi."}
	}
	return audit(ctx, s.pool, a, "session.needs_action", "session", id, nil)
}

// ---------- Permintaan pindah jadwal dari terapis ----------

type RescheduleRequest struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	PatientName   string     `json:"patient_name"`
	TherapistID   string     `json:"therapist_id"`
	TherapistName string     `json:"therapist_name"`
	StartAt       time.Time  `json:"start_at"`
	Reason        string     `json:"reason"`
	Proposal      *string    `json:"proposal"`
	RequestedAt   time.Time  `json:"requested_at"`
	HandledAt     *time.Time `json:"handled_at"`
	Resolution    *string    `json:"resolution"`
}

func (s *Store) rescheduleRequests(ctx context.Context, branchID string, open bool) ([]RescheduleRequest, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id::text, r.session_id::text, p.nama, s.therapist_id::text, u.name, s.start_at,
		       r.reason, r.proposal, r.requested_at, r.handled_at, r.resolution
		FROM mobile.reschedule_requests r
		JOIN mobile.sessions s ON s.id = r.session_id
		JOIN public.data_pasiens p ON p.id = s.patient_id
		JOIN public.users u ON u.id = r.requested_by
		WHERE s.branch_id = $1 AND (NOT $2 OR r.handled_at IS NULL)
		ORDER BY r.handled_at IS NOT NULL, r.requested_at DESC
		LIMIT 100
	`, branchID, open)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (RescheduleRequest, error) {
		var x RescheduleRequest
		err := r.Scan(&x.ID, &x.SessionID, &x.PatientName, &x.TherapistID, &x.TherapistName, &x.StartAt,
			&x.Reason, &x.Proposal, &x.RequestedAt, &x.HandledAt, &x.Resolution)
		x.StartAt, x.RequestedAt, x.HandledAt = x.StartAt.UTC(), x.RequestedAt.UTC(), utc(x.HandledAt)
		return x, err
	})
}

func (s *Store) handleRescheduleRequest(ctx context.Context, id int64, branches []string, by int64, resolution string, a actor) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mobile.reschedule_requests r SET handled_at = now(), handled_by = $2, resolution = $3
		FROM mobile.sessions s
		WHERE r.id = $1 AND s.id = r.session_id AND s.branch_id = ANY($4) AND r.handled_at IS NULL
	`, id, by, resolution, branches)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	return audit(ctx, s.pool, a, "reschedule_request.handle", "reschedule_request", strconv.FormatInt(id, 10),
		map[string]any{"resolution": resolution})
}
