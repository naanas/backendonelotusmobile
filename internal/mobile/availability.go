package mobile

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// ---------- Model ----------

type TherapistBlock struct {
	ID          string     `json:"id"`
	TherapistID string     `json:"therapist_id"`
	Kind        string     `json:"kind"` // once | weekly
	StartsAt    *time.Time `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
	Weekday     *int       `json:"weekday"`    // 1 = Senin … 7 = Minggu
	StartTime   *string    `json:"start_time"` // "13:00"
	EndTime     *string    `json:"end_time"`
	Note        *string    `json:"note"`
}

type LeaveRequest struct {
	ID               string     `json:"id"`
	TherapistID      string     `json:"therapist_id"`
	TherapistName    string     `json:"therapist_name"`
	StartsAt         time.Time  `json:"starts_at"`
	EndsAt           time.Time  `json:"ends_at"`
	AllDay           bool       `json:"all_day"`
	Reason           string     `json:"reason"`
	Note             *string    `json:"note"`
	Status           string     `json:"status"` // pending | approved | rejected | cancelled
	DecisionReason   *string    `json:"decision_reason"`
	DecidedAt        *time.Time `json:"decided_at"`
	CreatedAt        time.Time  `json:"created_at"`
	AffectedSessions int        `json:"affected_sessions"`
}

// ---------- Store ----------

// conflictingSessions: sesi Dijadwalkan/Hadir terapis yang bertabrakan dengan [from, to).
func (s *Store) conflictingSessions(ctx context.Context, q querier, therapistID int64, from, to time.Time) ([]Session, error) {
	rows, err := q.Query(ctx, sessionSelect+`
		WHERE s.therapist_id = $1 AND s.status IN ('awaiting_confirmation','scheduled','arrived')
		  AND s.start_at < $3 AND s.end_at > $2
		ORDER BY s.start_at
	`, therapistID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		ss, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ss)
	}
	return out, rows.Err()
}

func conflictMessage(list []Session) string {
	parts := []string{}
	for i, ss := range list {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("dan %d lainnya", len(list)-3))
			break
		}
		parts = append(parts, ss.StartAt.In(wib).Format("02/01 15.04")+" "+ss.PatientName)
	}
	return "Bentrok dengan sesi: " + strings.Join(parts, ", ") + "."
}

func (s *Store) blocks(ctx context.Context, therapistID int64) ([]TherapistBlock, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, therapist_id::text, kind, starts_at, ends_at, weekday,
		       to_char(start_time, 'HH24:MI'), to_char(end_time, 'HH24:MI'), note
		FROM mobile.therapist_blocks
		WHERE therapist_id = $1 AND (kind = 'weekly' OR ends_at > now())
		ORDER BY kind, weekday, start_time, starts_at
	`, therapistID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (TherapistBlock, error) {
		var b TherapistBlock
		err := r.Scan(&b.ID, &b.TherapistID, &b.Kind, &b.StartsAt, &b.EndsAt, &b.Weekday, &b.StartTime, &b.EndTime, &b.Note)
		b.StartsAt, b.EndsAt = utc(b.StartsAt), utc(b.EndsAt)
		return b, err
	})
}

func (s *Store) createBlock(ctx context.Context, b *TherapistBlock, a actor) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	tid := mustID(b.TherapistID)
	// TR-02: blok yang bertabrakan dengan sesi terjadwal ditolak dengan pesan berisi sesi yang bentrok.
	var conflicts []Session
	if b.Kind == "once" {
		conflicts, err = s.conflictingSessions(ctx, tx, tid, *b.StartsAt, *b.EndsAt)
	} else {
		conflicts, err = s.weeklyConflicts(ctx, tx, tid, *b.Weekday, *b.StartTime, *b.EndTime)
	}
	if err != nil {
		return "", err
	}
	if len(conflicts) > 0 {
		return "", &errUser{"starts_at", conflictMessage(conflicts)}
	}
	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO mobile.therapist_blocks (therapist_id, kind, starts_at, ends_at, weekday, start_time, end_time, note)
		VALUES ($1, $2, $3, $4, $5, $6::time, $7::time, $8) RETURNING id::text
	`, tid, b.Kind, b.StartsAt, b.EndsAt, b.Weekday, b.StartTime, b.EndTime, b.Note).Scan(&id)
	if err != nil {
		return "", err
	}
	if err := audit(ctx, tx, a, "therapist_block.create", "therapist_block", id, b); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

// weeklyConflicts: sesi mendatang di hari & jam blok mingguan.
func (s *Store) weeklyConflicts(ctx context.Context, q querier, therapistID int64, weekday int, start, end string) ([]Session, error) {
	rows, err := q.Query(ctx, sessionSelect+`
		WHERE s.therapist_id = $1 AND s.status IN ('awaiting_confirmation','scheduled','arrived')
		  AND s.start_at > now()
		  AND extract(isodow FROM s.start_at AT TIME ZONE 'Asia/Jakarta') = $2
		  AND (s.start_at AT TIME ZONE 'Asia/Jakarta')::time < $4::time
		  AND (s.end_at AT TIME ZONE 'Asia/Jakarta')::time > $3::time
		ORDER BY s.start_at
	`, therapistID, weekday, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		ss, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *ss)
	}
	return out, rows.Err()
}

func (s *Store) deleteBlock(ctx context.Context, id string, therapistID int64, a actor) error {
	if !isUUID(id) {
		return errNotFound
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM mobile.therapist_blocks WHERE id = $1 AND therapist_id = $2`, id, therapistID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	return audit(ctx, s.pool, a, "therapist_block.delete", "therapist_block", id, nil)
}

const leaveSelect = `
	SELECT l.id::text, l.therapist_id::text, u.name, l.starts_at, l.ends_at, l.all_day, l.reason, l.note, l.status,
	       l.decision_reason, l.decided_at, l.created_at,
	       (SELECT count(*) FROM mobile.sessions s WHERE s.therapist_id = l.therapist_id
	          AND s.status IN ('awaiting_confirmation','scheduled','arrived') AND s.start_at < l.ends_at AND s.end_at > l.starts_at)
	FROM mobile.leave_requests l JOIN public.users u ON u.id = l.therapist_id
`

func scanLeave(r pgx.Row) (LeaveRequest, error) {
	var l LeaveRequest
	err := r.Scan(&l.ID, &l.TherapistID, &l.TherapistName, &l.StartsAt, &l.EndsAt, &l.AllDay, &l.Reason, &l.Note,
		&l.Status, &l.DecisionReason, &l.DecidedAt, &l.CreatedAt, &l.AffectedSessions)
	l.StartsAt, l.EndsAt, l.CreatedAt, l.DecidedAt = l.StartsAt.UTC(), l.EndsAt.UTC(), l.CreatedAt.UTC(), utc(l.DecidedAt)
	return l, err
}

func (s *Store) leave(ctx context.Context, id string) (*LeaveRequest, error) {
	if !isUUID(id) {
		return nil, errNotFound
	}
	l, err := scanLeave(s.pool.QueryRow(ctx, leaveSelect+` WHERE l.id = $1`, id))
	if err != nil {
		return nil, noRows(err)
	}
	return &l, nil
}

// leaves: [therapistID] = milik sendiri; selain itu semua terapis di cabang-cabang [branches].
func (s *Store) leaves(ctx context.Context, therapistID *int64, branches []string, status string) ([]LeaveRequest, error) {
	rows, err := s.pool.Query(ctx, leaveSelect+`
		WHERE ($1::bigint IS NULL OR l.therapist_id = $1)
		  AND ($1::bigint IS NOT NULL OR EXISTS (SELECT 1 FROM mobile.staff_branches sb
		       WHERE sb.user_id = l.therapist_id AND sb.branch_id = ANY($2)))
		  AND ($3 = '' OR l.status = $3)
		ORDER BY l.status <> 'pending', l.starts_at DESC
		LIMIT 100
	`, therapistID, branches, status)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LeaveRequest, error) { return scanLeave(r) })
}

func (s *Store) createLeave(ctx context.Context, l *LeaveRequest, a actor) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mobile.leave_requests (therapist_id, starts_at, ends_at, all_day, reason, note)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text
	`, mustID(l.TherapistID), l.StartsAt, l.EndsAt, l.AllDay, l.Reason, l.Note).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, audit(ctx, s.pool, a, "leave.create", "leave_request", id, nil)
}

// cancelLeave: pengaju membatalkan selama masih Menunggu (TR-03).
func (s *Store) cancelLeave(ctx context.Context, id string, therapistID int64, a actor) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mobile.leave_requests SET status = 'cancelled' WHERE id = $1 AND therapist_id = $2 AND status = 'pending'
	`, id, therapistID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return &errUser{"status", "Pengajuan sudah diproses, tidak bisa dibatalkan."}
	}
	return audit(ctx, s.pool, a, "leave.cancel", "leave_request", id, nil)
}

// decideLeave: owner menyetujui/menolak (OW-06). Persetujuan tidak bisa dibatalkan.
// Sesi di rentang cuti tidak dipindah otomatis — owner/kasir memindahkannya lewat KS-08.
func (s *Store) decideLeave(ctx context.Context, id string, approve bool, reason *string, by int64, a actor) error {
	status := "rejected"
	if approve {
		status = "approved"
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE mobile.leave_requests SET status = $2, decided_by = $3, decided_at = now(), decision_reason = $4
		WHERE id = $1 AND status = 'pending'
	`, id, status, by, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return &errUser{"status", "Pengajuan ini sudah diproses."}
	}
	return audit(ctx, s.pool, a, "leave."+status, "leave_request", id, map[string]any{"reason": reason})
}

// ---------- Reset password (OW-06) ----------

type PasswordResetRequest struct {
	ID         string     `json:"id"`
	Username   string     `json:"username"`
	UserID     *string    `json:"user_id"` // null = username tidak terdaftar
	Name       *string    `json:"name"`
	Note       *string    `json:"note"`
	CreatedAt  time.Time  `json:"created_at"`
	HandledAt  *time.Time `json:"handled_at"`
	Resolution *string    `json:"resolution"`
}

func (s *Store) passwordResetRequests(ctx context.Context, open bool) ([]PasswordResetRequest, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id::text, r.username, r.user_id::text, u.name, r.note, r.created_at, r.handled_at, r.resolution
		FROM mobile.password_reset_requests r LEFT JOIN public.users u ON u.id = r.user_id
		WHERE NOT $1 OR r.handled_at IS NULL
		ORDER BY r.handled_at IS NOT NULL, r.created_at DESC LIMIT 100
	`, open)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PasswordResetRequest, error) {
		var x PasswordResetRequest
		err := r.Scan(&x.ID, &x.Username, &x.UserID, &x.Name, &x.Note, &x.CreatedAt, &x.HandledAt, &x.Resolution)
		x.CreatedAt, x.HandledAt = x.CreatedAt.UTC(), utc(x.HandledAt)
		return x, err
	})
}

// tempPassword: password sementara 10 karakter tanpa huruf yang mudah tertukar (ditampilkan sekali).
func tempPassword() (string, error) {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 10)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b), nil
}

// resetStaffPassword memasang password sementara, wajib ganti saat login (UM-05), dan mencabut semua token.
func resetStaffPassword(ctx context.Context, tx pgx.Tx, userID int64) (string, error) {
	pw, err := tempPassword()
	if err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE public.users SET password = $2, updated_at = now() WHERE id = $1`, userID, string(hash)); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE mobile.staff SET must_change_password = true, failed_logins = 0, locked_until = NULL, updated_at = now()
		WHERE user_id = $1
	`, userID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mobile.api_tokens WHERE user_id = $1`, userID); err != nil {
		return "", err
	}
	return pw, nil
}

// resolvePasswordReset: reset → password sementara (dikembalikan sekali), reject → ditutup.
func (s *Store) resolvePasswordReset(ctx context.Context, id int64, reset bool, by int64, a actor) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var userID *int64
	err = tx.QueryRow(ctx, `
		SELECT r.user_id FROM mobile.password_reset_requests r WHERE r.id = $1 AND r.handled_at IS NULL FOR UPDATE
	`, id).Scan(&userID)
	if err != nil {
		return "", noRows(err)
	}
	resolution, pw := "rejected", ""
	if reset {
		if userID == nil {
			return "", &errUser{"username", "Username ini tidak terdaftar. Tolak permintaan ini."}
		}
		if pw, err = resetStaffPassword(ctx, tx, *userID); err != nil {
			return "", err
		}
		resolution = "reset"
	}
	if _, err := tx.Exec(ctx, `
		UPDATE mobile.password_reset_requests SET handled_at = now(), handled_by = $2, resolution = $3 WHERE id = $1
	`, id, by, resolution); err != nil {
		return "", err
	}
	if err := audit(ctx, tx, a, "password_reset."+resolution, "password_reset_request", strconv.FormatInt(id, 10), nil); err != nil {
		return "", err
	}
	return pw, tx.Commit(ctx)
}

// ---------- Handler ----------

// therapistScope: terapis hanya miliknya; kasir/owner boleh terapis lain yang satu cabang.
func (h *Handler) therapistScope(c *gin.Context, param string) (int64, bool) {
	u := currentUser(c)
	me := mustID(u.ID)
	if param == "" || param == u.ID {
		return me, true
	}
	if u.OnlyTherapist() {
		forbidden(c)
		return 0, false
	}
	id, err := strconv.ParseInt(param, 10, 64)
	if err != nil {
		badRequest(c, map[string][]string{"therapist_id": {"Terapis tidak dikenal."}})
		return 0, false
	}
	for _, b := range u.Branches {
		ids, err := h.store.candidateTherapists(c.Request.Context(), h.store.pool, b.ID, &id)
		if err == nil && len(ids) > 0 {
			return id, true
		}
	}
	forbidden(c)
	return 0, false
}

// GET /v1/therapist-blocks?therapist_id=
func (h *Handler) listBlocks(c *gin.Context) {
	tid, ok := h.therapistScope(c, c.Query("therapist_id"))
	if !ok {
		return
	}
	list, err := h.store.blocks(c.Request.Context(), tid)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

var clockRe = strings.NewReplacer(".", ":")

func parseClock(s *string) (*string, bool) {
	if s == nil {
		return nil, false
	}
	v := clockRe.Replace(strings.TrimSpace(*s))
	if _, err := time.Parse("15:04", v); err != nil {
		return nil, false
	}
	return &v, true
}

// POST /v1/therapist-blocks — terapis menandai jam tidak tersedia, sekali atau mingguan (TR-02).
func (h *Handler) createBlock(c *gin.Context) {
	var req struct {
		Kind      string  `json:"kind"`
		StartsAt  string  `json:"starts_at"`
		EndsAt    string  `json:"ends_at"`
		Weekday   *int    `json:"weekday"`
		StartTime *string `json:"start_time"`
		EndTime   *string `json:"end_time"`
		Note      *string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	u := currentUser(c)
	b := &TherapistBlock{TherapistID: u.ID, Kind: req.Kind, Note: trimPtr(req.Note)}
	errs := map[string][]string{}
	switch req.Kind {
	case "once":
		from, ok1 := parseTime(req.StartsAt)
		to, ok2 := parseTime(req.EndsAt)
		switch {
		case !ok1:
			errs["starts_at"] = []string{"Isi waktu mulai."}
		case !ok2 || !to.After(from):
			errs["ends_at"] = []string{"Waktu selesai harus setelah waktu mulai."}
		case to.Before(time.Now()):
			errs["ends_at"] = []string{"Waktu sudah lewat."}
		}
		b.StartsAt, b.EndsAt = &from, &to
	case "weekly":
		st, ok1 := parseClock(req.StartTime)
		et, ok2 := parseClock(req.EndTime)
		if req.Weekday == nil || *req.Weekday < 1 || *req.Weekday > 7 {
			errs["weekday"] = []string{"Pilih hari."}
		}
		if !ok1 {
			errs["start_time"] = []string{"Isi jam mulai, mis. 13:00."}
		}
		if !ok2 || (ok1 && *et <= *st) {
			errs["end_time"] = []string{"Jam selesai harus setelah jam mulai."}
		}
		b.Weekday, b.StartTime, b.EndTime = req.Weekday, st, et
	default:
		errs["kind"] = []string{"Pilih sekali atau berulang tiap minggu."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	id, err := h.store.createBlock(c.Request.Context(), b, staffActor(c))
	if err != nil {
		storeError(c, err)
		return
	}
	b.ID = id
	data(c, http.StatusCreated, b)
}

// DELETE /v1/therapist-blocks/{id}
func (h *Handler) deleteBlock(c *gin.Context) {
	if err := h.store.deleteBlock(c.Request.Context(), strings.ToLower(c.Param("id")), mustID(currentUser(c).ID), staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}

// GET /v1/leave-requests?status= — terapis: miliknya; owner/kasir: terapis di cabangnya.
func (h *Handler) listLeaves(c *gin.Context) {
	u := currentUser(c)
	var mine *int64
	if u.OnlyTherapist() || c.Query("scope") == "mine" {
		me := mustID(u.ID)
		mine = &me
	}
	branches := make([]string, len(u.Branches))
	for i, b := range u.Branches {
		branches[i] = b.ID
	}
	list, err := h.store.leaves(c.Request.Context(), mine, branches, c.Query("status"))
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// POST /v1/leave-requests — terapis mengajukan cuti (TR-03). Respons membawa jumlah sesi terdampak.
func (h *Handler) createLeave(c *gin.Context) {
	var req struct {
		StartsAt string  `json:"starts_at"`
		EndsAt   string  `json:"ends_at"`
		AllDay   bool    `json:"all_day"`
		Reason   string  `json:"reason"`
		Note     *string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	errs := map[string][]string{}
	from, ok1 := parseTime(req.StartsAt)
	to, ok2 := parseTime(req.EndsAt)
	if req.AllDay {
		// Tanggal saja: cuti seharian dari awal tanggal mulai sampai akhir tanggal selesai.
		from, to = dayStart(from), dayStart(to).AddDate(0, 0, 1)
	}
	switch {
	case !ok1:
		errs["starts_at"] = []string{"Isi tanggal mulai."}
	case from.Before(dayStart(time.Now())):
		errs["starts_at"] = []string{"Tanggal mulai tidak boleh di masa lalu."}
	}
	if !ok2 || !to.After(from) {
		errs["ends_at"] = []string{"Tanggal selesai harus setelah tanggal mulai."}
	}
	if strings.TrimSpace(req.Reason) == "" {
		errs["reason"] = []string{"Pilih alasan."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	ctx := c.Request.Context()
	l := &LeaveRequest{TherapistID: currentUser(c).ID, StartsAt: from, EndsAt: to, AllDay: req.AllDay,
		Reason: strings.TrimSpace(req.Reason), Note: trimPtr(req.Note)}
	id, err := h.store.createLeave(ctx, l, staffActor(c))
	if err != nil {
		serverError(c, err)
		return
	}
	saved, err := h.store.leave(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusCreated, saved)
}

// POST /v1/leave-requests/{id}/cancel
func (h *Handler) cancelLeave(c *gin.Context) {
	id := strings.ToLower(c.Param("id"))
	if !isUUID(id) {
		notFound(c)
		return
	}
	if err := h.store.cancelLeave(c.Request.Context(), id, mustID(currentUser(c).ID), staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}

// POST /v1/leave-requests/{id}/decision — owner: { approve, reason } (alasan wajib bila ditolak).
// Respons: pengajuan + sesi terdampak untuk dipindah (KS-08).
func (h *Handler) decideLeave(c *gin.Context) {
	var req struct {
		Approve bool    `json:"approve"`
		Reason  *string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)
	reason := trimPtr(req.Reason)
	if !req.Approve && reason == nil {
		badRequest(c, map[string][]string{"reason": {"Alasan wajib diisi."}})
		return
	}
	ctx := c.Request.Context()
	l, err := h.store.leave(ctx, strings.ToLower(c.Param("id")))
	if err != nil {
		storeError(c, err)
		return
	}
	if _, ok := h.therapistScope(c, l.TherapistID); !ok {
		return
	}
	if err := h.store.decideLeave(ctx, l.ID, req.Approve, reason, mustID(currentUser(c).ID), staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	saved, err := h.store.leave(ctx, l.ID)
	if err != nil {
		serverError(c, err)
		return
	}
	affected := []Session{}
	if req.Approve {
		if affected, err = h.store.conflictingSessions(ctx, h.store.pool, mustID(l.TherapistID), l.StartsAt, l.EndsAt); err != nil {
			serverError(c, err)
			return
		}
	}
	data(c, http.StatusOK, gin.H{"leave_request": saved, "affected_sessions": affected})
}

// GET /v1/password-reset-requests?open=true — owner (OW-06).
func (h *Handler) listPasswordResets(c *gin.Context) {
	list, err := h.store.passwordResetRequests(c.Request.Context(), c.DefaultQuery("open", "true") == "true")
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// POST /v1/password-reset-requests/{id}/decision — { approve } → password sementara ditampilkan sekali.
func (h *Handler) resolvePasswordReset(c *gin.Context) {
	var req struct {
		Approve bool `json:"approve"`
	}
	_ = c.ShouldBindJSON(&req)
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		notFound(c)
		return
	}
	pw, err := h.store.resolvePasswordReset(c.Request.Context(), id, req.Approve, mustID(currentUser(c).ID), staffActor(c))
	if err != nil {
		storeError(c, err)
		return
	}
	if pw == "" {
		noContent(c, http.StatusNoContent)
		return
	}
	data(c, http.StatusOK, gin.H{"temporary_password": pw})
}
