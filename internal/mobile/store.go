package mobile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errNotFound = errors.New("not found")

// Store membaca tabel lama Laravel (`public.users`, `public.data_pasiens`, `public.perawatan`)
// apa adanya dan menyimpan data aplikasi di schema `mobile` (supabase/migrations/003_mobile_schema.sql).
type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func noRows(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	return err
}

// ---------- Auth ----------

type loginRow struct {
	UserID       int64
	PasswordHash string
	UserStatus   *string
	StaffActive  bool
	LockedUntil  *time.Time
}

func (s *Store) loginRow(ctx context.Context, username string) (*loginRow, error) {
	var r loginRow
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.password, u.status, st.is_active, st.locked_until
		FROM public.users u
		JOIN mobile.staff st ON st.user_id = u.id
		WHERE lower(u.username) = lower($1) AND u.deleted_at IS NULL
	`, username).Scan(&r.UserID, &r.PasswordHash, &r.UserStatus, &r.StaffActive, &r.LockedUntil)
	if err != nil {
		return nil, noRows(err)
	}
	return &r, nil
}

// recordFailedLogin menaikkan hitungan gagal; mengunci akun bila mencapai [maxAttempts].
func (s *Store) recordFailedLogin(ctx context.Context, userID int64, maxAttempts int, lockFor time.Duration) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mobile.staff SET
			failed_logins = CASE WHEN failed_logins + 1 >= $2 THEN 0 ELSE failed_logins + 1 END,
			locked_until  = CASE WHEN failed_logins + 1 >= $2 THEN now() + $3::interval ELSE locked_until END
		WHERE user_id = $1
	`, userID, maxAttempts, fmt.Sprintf("%d seconds", int(lockFor.Seconds())))
	return err
}

func (s *Store) resetFailedLogins(ctx context.Context, userID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE mobile.staff SET failed_logins = 0, locked_until = NULL, last_login_at = now() WHERE user_id = $1`, userID)
	return err
}

func (s *Store) createToken(ctx context.Context, userID int64, token, device string, ttl time.Duration) error {
	var expires *time.Time
	if ttl > 0 {
		t := time.Now().Add(ttl)
		expires = &t
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mobile.api_tokens (user_id, token_hash, device_name, expires_at) VALUES ($1, $2, $3, $4)
	`, userID, hashToken(token), device, expires)
	return err
}

func (s *Store) deleteToken(ctx context.Context, token string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM mobile.api_tokens WHERE token_hash = $1`, hashToken(token))
	return err
}

// userByToken mengembalikan staf aktif pemilik token yang masih berlaku.
func (s *Store) userByToken(ctx context.Context, token string) (*StaffUser, error) {
	var userID int64
	err := s.pool.QueryRow(ctx, `
		UPDATE mobile.api_tokens t SET last_used_at = now()
		FROM mobile.staff st, public.users u
		WHERE t.token_hash = $1
		  AND (t.expires_at IS NULL OR t.expires_at > now())
		  AND st.user_id = t.user_id AND st.is_active
		  AND u.id = t.user_id AND u.deleted_at IS NULL
		RETURNING t.user_id
	`, hashToken(token)).Scan(&userID)
	if err != nil {
		return nil, noRows(err)
	}
	return s.staffUser(ctx, userID)
}

func (s *Store) staffUser(ctx context.Context, userID int64) (*StaffUser, error) {
	u := StaffUser{ID: strconv.FormatInt(userID, 10), Branches: []Branch{}}
	err := s.pool.QueryRow(ctx, `
		SELECT u.username, u.name, st.roles, st.must_change_password
		FROM public.users u JOIN mobile.staff st ON st.user_id = u.id
		WHERE u.id = $1
	`, userID).Scan(&u.Username, &u.Name, &u.Roles, &u.MustChangePassword)
	if err != nil {
		return nil, noRows(err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT b.id, b.name, b.address
		FROM mobile.staff_branches sb JOIN mobile.branches b ON b.id = sb.branch_id
		WHERE sb.user_id = $1 AND b.is_active ORDER BY b.name
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b Branch
		if err := rows.Scan(&b.ID, &b.Name, &b.Address); err != nil {
			return nil, err
		}
		u.Branches = append(u.Branches, b)
	}
	return &u, rows.Err()
}

func (s *Store) passwordHash(ctx context.Context, userID int64) (string, error) {
	var h string
	err := s.pool.QueryRow(ctx, `SELECT password FROM public.users WHERE id = $1`, userID).Scan(&h)
	return h, noRows(err)
}

// setPassword mengganti password di public.users (dipakai bersama sistem Laravel) dan
// mencabut token perangkat lain.
func (s *Store) setPassword(ctx context.Context, userID int64, hash, keepToken string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE public.users SET password = $2, updated_at = now() WHERE id = $1`, userID, hash); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE mobile.staff SET must_change_password = false, updated_at = now() WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mobile.api_tokens WHERE user_id = $1 AND token_hash <> $2`, userID, hashToken(keepToken)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) createPasswordResetRequest(ctx context.Context, username string, note *string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mobile.password_reset_requests (username, user_id, note)
		VALUES ($1, (SELECT id FROM public.users WHERE lower(username) = lower($1) AND deleted_at IS NULL LIMIT 1), $2)
	`, username, note)
	return err
}

// ---------- Sesi ----------

const sessionSelect = `
	SELECT s.id::text, s.patient_id::text, p.nama, p.nomor, s.therapist_id::text, tu.name,
	       s.service_id::text, sv.name, s.branch_id, s.start_at, s.duration_min, s.status, s.room,
	       s.home_visit, s.note, s.arrived_at, s.started_at, s.ended_at, s.source, s.needs_action,
	       NOT EXISTS (SELECT 1 FROM public.perawatan pr WHERE pr.data_pasien_id = s.patient_id AND pr.deleted_at IS NULL)
	       AND NOT EXISTS (SELECT 1 FROM mobile.sessions o WHERE o.patient_id = s.patient_id AND o.start_at < s.start_at
	                       AND o.status IN ('done','unpaid','paid'))
	FROM mobile.sessions s
	JOIN public.data_pasiens p ON p.id = s.patient_id
	JOIN public.users tu ON tu.id = s.therapist_id
	JOIN mobile.services sv ON sv.id = s.service_id
`

func scanSession(row pgx.Row) (*Session, error) {
	var ss Session
	var hv []byte
	err := row.Scan(&ss.ID, &ss.PatientID, &ss.PatientName, &ss.PatientNumber, &ss.TherapistID, &ss.TherapistName,
		&ss.ServiceID, &ss.ServiceName, &ss.BranchID, &ss.StartAt, &ss.DurationMin, &ss.Status, &ss.Room,
		&hv, &ss.Note, &ss.ArrivedAt, &ss.StartedAt, &ss.EndedAt, &ss.Source, &ss.NeedsAction, &ss.IsNewPatient)
	if err != nil {
		return nil, err
	}
	ss.StartAt = ss.StartAt.UTC()
	ss.ArrivedAt, ss.StartedAt, ss.EndedAt = utc(ss.ArrivedAt), utc(ss.StartedAt), utc(ss.EndedAt)
	if len(hv) > 0 && string(hv) != "null" {
		ss.HomeVisit = &HomeVisit{}
		if err := json.Unmarshal(hv, ss.HomeVisit); err != nil {
			return nil, err
		}
	}
	return &ss, nil
}

// sessions dalam rentang [from, to) di satu cabang, urut start_at.
func (s *Store) sessions(ctx context.Context, branchID string, from, to time.Time, therapistID *int64) ([]Session, error) {
	rows, err := s.pool.Query(ctx, sessionSelect+`
		WHERE s.branch_id = $1 AND s.start_at >= $2 AND s.start_at < $3
		  AND ($4::bigint IS NULL OR s.therapist_id = $4)
		ORDER BY s.start_at, s.id
	`, branchID, from, to, therapistID)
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

func (s *Store) session(ctx context.Context, id string) (*Session, error) {
	if !isUUID(id) {
		return nil, errNotFound
	}
	ss, err := scanSession(s.pool.QueryRow(ctx, sessionSelect+` WHERE s.id = $1`, id))
	return ss, noRows(err)
}

func (s *Store) createRescheduleRequest(ctx context.Context, sessionID string, by int64, reason string, proposal *string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO mobile.reschedule_requests (session_id, requested_by, reason, proposal, requested_at)
		VALUES ($1, $2, $3, $4, $5)
	`, sessionID, by, reason, proposal, at)
	return err
}

// hasHomeVisitWith: terapis punya home visit aktif hari ini dengan pasien → boleh lihat alamat (§7, TR-05).
func (s *Store) hasHomeVisitWith(ctx context.Context, therapistID, patientID int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM mobile.sessions
			WHERE therapist_id = $1 AND patient_id = $2 AND home_visit IS NOT NULL
			  AND status IN ('scheduled','arrived','running')
			  AND start_at::date = (now() AT TIME ZONE 'Asia/Jakarta')::date)
	`, therapistID, patientID).Scan(&ok)
	return ok, err
}

// ---------- Pasien ----------

const patientSelect = `
	SELECT p.id::text, p.nomor, p.nama, p.ttl, p.tempat_lahir, p.tlp, p.alamat, p.gender, p.instansi,
	       p.hobi, p.tb::float8, p.bb::float8, n.medical_alert,
	       pk.name, pk.remaining, pk.total, pk.expires_at,
	       GREATEST(
	         (SELECT max(ses.start_at) FROM mobile.sessions ses WHERE ses.patient_id = p.id AND ses.status IN ('done','unpaid','paid')),
	         (SELECT max(pr.created_at) AT TIME ZONE 'Asia/Jakarta' FROM public.perawatan pr WHERE pr.data_pasien_id = p.id AND pr.deleted_at IS NULL)
	       ),
	       p.deleted_at AT TIME ZONE 'Asia/Jakarta'
	FROM public.data_pasiens p
	LEFT JOIN mobile.patient_notes n ON n.patient_id = p.id
	LEFT JOIN LATERAL (
	  SELECT name, remaining, total, expires_at FROM mobile.patient_packages
	  WHERE patient_id = p.id AND remaining > 0 AND (expires_at IS NULL OR expires_at > now())
	  ORDER BY expires_at NULLS LAST, created_at LIMIT 1
	) pk ON true
`

func scanPatient(row pgx.Row) (*Patient, error) {
	var p Patient
	var birth *time.Time
	var pkName *string
	var pkRemaining, pkTotal *int
	var pkExpires *time.Time
	err := row.Scan(&p.ID, &p.Number, &p.Name, &birth, &p.BirthPlace, &p.Phone, &p.Address, &p.Gender,
		&p.Institution, &p.Hobby, &p.HeightCm, &p.WeightKg, &p.MedicalAlert,
		&pkName, &pkRemaining, &pkTotal, &pkExpires, &p.LastVisitAt, &p.ArchivedAt)
	if err != nil {
		return nil, err
	}
	if birth != nil {
		d := Day(*birth)
		p.BirthDate = &d
	}
	p.Gender = normalizeGender(p.Gender)
	p.LastVisitAt, p.ArchivedAt = utc(p.LastVisitAt), utc(p.ArchivedAt)
	if pkName != nil {
		p.ActivePackage = &PackageSummary{Name: *pkName, Remaining: *pkRemaining, Total: *pkTotal, ExpiresAt: utc(pkExpires)}
	}
	return &p, nil
}

// Data lama berisi "L", "P", "Laki - Laki", "Perempuan".
func normalizeGender(g *string) *string {
	if g == nil {
		return nil
	}
	var v string
	switch strings.ToLower(strings.TrimSpace(*g)) {
	case "l", "laki - laki", "laki-laki", "laki laki":
		v = "L"
	case "p", "perempuan":
		v = "P"
	default:
		return nil
	}
	return &v
}

// patient: [withArchived] untuk owner (OW-03 pulihkan arsip).
func (s *Store) patient(ctx context.Context, id int64, withArchived ...bool) (*Patient, error) {
	cond := ` AND p.deleted_at IS NULL`
	if len(withArchived) > 0 && withArchived[0] {
		cond = ``
	}
	p, err := scanPatient(s.pool.QueryRow(ctx, patientSelect+` WHERE p.id = $1`+cond, id))
	return p, noRows(err)
}

// patientFilter = FilterChips KS-03 / OW-03.
type patientFilter struct {
	Archived   bool // hanya arsip (owner)
	HasPackage bool // punya paket aktif
	Away       bool // belum kembali > 30 hari
	Unpaid     bool // punya tagihan belum lunas
}

// searchPatients: nama, nomor (`0412` / `#0412`), atau 4 digit akhir HP. [mineOf] = pasien yang pernah
// ditangani terapis tsb. (TR-06).
func (s *Store) searchPatients(ctx context.Context, q string, mineOf *int64, f patientFilter, page, perPage int) ([]Patient, int, error) {
	q = strings.TrimPrefix(strings.TrimSpace(q), "#")
	where := []string{"p.deleted_at IS NULL"}
	if f.Archived {
		where[0] = "p.deleted_at IS NOT NULL"
	}
	if f.HasPackage {
		where = append(where, `EXISTS (SELECT 1 FROM mobile.patient_packages pp WHERE pp.patient_id = p.id
			AND pp.remaining > 0 AND (pp.expires_at IS NULL OR pp.expires_at > now()))`)
	}
	if f.Unpaid {
		where = append(where, `EXISTS (SELECT 1 FROM mobile.invoices iv WHERE iv.patient_id = p.id
			AND iv.status IN ('unpaid','pending','pending_verify','partial'))`)
	}
	if f.Away {
		// Pernah datang, tapi kunjungan terakhir (sesi baru maupun catatan lama) lebih dari 30 hari lalu.
		where = append(where, `GREATEST(
			(SELECT max(ses.start_at) FROM mobile.sessions ses WHERE ses.patient_id = p.id AND ses.status IN ('done','unpaid','paid')),
			(SELECT max(pr.created_at) AT TIME ZONE 'Asia/Jakarta' FROM public.perawatan pr WHERE pr.data_pasien_id = p.id AND pr.deleted_at IS NULL)
		) < now() - interval '30 days'
		AND NOT EXISTS (SELECT 1 FROM mobile.sessions up WHERE up.patient_id = p.id
			AND up.status IN ('awaiting_confirmation','scheduled','arrived','running'))`)
	}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	if q != "" {
		if n, err := strconv.ParseInt(q, 10, 64); err == nil {
			cond := "p.nomor = " + arg(n)
			if len(q) == 4 {
				cond += " OR right(regexp_replace(coalesce(p.tlp, ''), '\\D', '', 'g'), 4) = " + arg(q)
			}
			where = append(where, "("+cond+")")
		} else {
			where = append(where, "p.nama ILIKE "+arg("%"+escapeLike(q)+"%"))
		}
	}
	if mineOf != nil {
		where = append(where, "EXISTS (SELECT 1 FROM mobile.sessions ms WHERE ms.patient_id = p.id AND ms.therapist_id = "+arg(*mineOf)+")")
	}
	cond := strings.Join(where, " AND ")

	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM public.data_pasiens p WHERE `+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := "p.nama, p.id"
	if q != "" && mineOf == nil {
		order = "p.nomor DESC, p.id"
	}
	rows, err := s.pool.Query(ctx, patientSelect+` WHERE `+cond+` ORDER BY `+order+
		` LIMIT `+arg(perPage)+` OFFSET `+arg((page-1)*perPage), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Patient{}
	for rows.Next() {
		p, err := scanPatient(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *p)
	}
	return out, total, rows.Err()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// legacyRecords: kolom `perawatan` urut seperti sistem lama, terbaru dulu.
func (s *Store) legacyRecords(ctx context.Context, patientID int64) ([]LegacyRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT coalesce(created_at, updated_at, 'epoch'), keluhan, penyebab, lama_cedera, analisa, treatment,
		       bagian_penenang, kesimpulan, terapis, hasil_rontgen
		FROM public.perawatan
		WHERE data_pasien_id = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC NULLS LAST, id DESC
	`, patientID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := []string{"Keluhan", "Penyebab", "Lama cedera", "Analisa", "Treatment", "Bagian penenang", "Kesimpulan", "Terapis", "Hasil rontgen"}
	out := []LegacyRecord{}
	for rows.Next() {
		var date time.Time
		vals := make([]*string, len(labels))
		dest := []any{&date}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		// Kolom timestamp tanpa zona di Laravel = waktu lokal Malang (WIB).
		date = time.Date(date.Year(), date.Month(), date.Day(), date.Hour(), date.Minute(), date.Second(), 0, wib)
		fields := orderedPairs{}
		for i, v := range vals {
			if v != nil && strings.TrimSpace(*v) != "" && strings.TrimSpace(*v) != "-" {
				fields = append(fields, [2]string{labels[i], *v})
			}
		}
		out = append(out, LegacyRecord{Date: date.UTC(), Fields: fields})
	}
	return out, rows.Err()
}

var wib = time.FixedZone("WIB", 7*3600)

// ---------- Rekam sesi ----------

const recordSelect = `
	SELECT id::text, session_id::text, patient_id::text, therapist_id::text, complaint, cause, cause_note,
	       injury_duration, injury_duration_unit, treated_areas, calming_areas, pain_before, pain_after,
	       analysis, analysis_tags, treatments, treatment_note, conclusion, conclusion_tags, attachments,
	       version, updated_at
	FROM mobile.session_records
`

func scanRecord(row pgx.Row) (*SessionRecord, error) {
	var r SessionRecord
	var att []byte
	err := row.Scan(&r.ID, &r.SessionID, &r.PatientID, &r.TherapistID, &r.Complaint, &r.Cause, &r.CauseNote,
		&r.InjuryDuration, &r.InjuryDurationUnit, &r.TreatedAreas, &r.CalmingAreas, &r.PainBefore, &r.PainAfter,
		&r.Analysis, &r.AnalysisTags, &r.Treatments, &r.TreatmentNote, &r.Conclusion, &r.ConclusionTags, &att,
		&r.Version, &r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	r.UpdatedAt = utc(r.UpdatedAt)
	r.Attachments = []Attachment{}
	if err := json.Unmarshal(att, &r.Attachments); err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *Store) recordForSession(ctx context.Context, sessionID string) (*SessionRecord, error) {
	if !isUUID(sessionID) {
		return nil, errNotFound
	}
	r, err := scanRecord(s.pool.QueryRow(ctx, recordSelect+` WHERE session_id = $1`, sessionID))
	return r, noRows(err)
}

func (s *Store) recordHistory(ctx context.Context, patientID int64, page, perPage int) ([]SessionRecord, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM mobile.session_records WHERE patient_id = $1`, patientID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, recordSelect+` WHERE patient_id = $1 ORDER BY created_at DESC, id LIMIT $2 OFFSET $3`,
		patientID, perPage, (page-1)*perPage)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []SessionRecord{}
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *r)
	}
	return out, total, rows.Err()
}

// errConflict membawa versi server untuk 409 edit_conflict (§8.4).
type errConflict struct{ server *SessionRecord }

func (e *errConflict) Error() string { return "edit conflict" }

// errForbidden = rekam sesi milik terapis lain.
var errForbidden = errors.New("forbidden")

// errSessionMismatch = id rekam sudah dipakai untuk sesi lain.
var errSessionMismatch = errors.New("record belongs to another session")

// upsertRecord menyimpan rekam sesi secara idempoten. Versi dikunci dengan SELECT … FOR UPDATE agar dua
// kiriman bersamaan tidak saling menimpa. base_version < versi server → konflik, terapis yang memilih.
func (s *Store) upsertRecord(ctx context.Context, id string, therapistID int64, in *SessionRecordInput) (*SessionRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Satu sesi hanya punya satu rekam; kunci baris berdasarkan id maupun session_id.
	cur, err := scanRecord(tx.QueryRow(ctx, recordSelect+` WHERE id = $1 OR session_id = $2 FOR UPDATE`, id, in.SessionID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	if cur != nil {
		if cur.TherapistID != strconv.FormatInt(therapistID, 10) {
			return nil, errForbidden
		}
		if cur.ID == id && cur.SessionID != in.SessionID {
			return nil, errSessionMismatch
		}
		if cur.ID != id || in.BaseVersion < cur.Version {
			return nil, &errConflict{server: cur}
		}
	}

	att, err := json.Marshal(nonNil(in.Attachments))
	if err != nil {
		return nil, err
	}
	var patientID int64
	if err := tx.QueryRow(ctx, `SELECT patient_id FROM mobile.sessions WHERE id = $1`, in.SessionID).Scan(&patientID); err != nil {
		return nil, noRows(err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO mobile.session_records (
			id, session_id, patient_id, therapist_id, complaint, cause, cause_note, injury_duration,
			injury_duration_unit, treated_areas, calming_areas, pain_before, pain_after, analysis, analysis_tags,
			treatments, treatment_note, conclusion, conclusion_tags, attachments, version)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,1)
		ON CONFLICT (id) DO UPDATE SET
			complaint = EXCLUDED.complaint, cause = EXCLUDED.cause, cause_note = EXCLUDED.cause_note,
			injury_duration = EXCLUDED.injury_duration, injury_duration_unit = EXCLUDED.injury_duration_unit,
			treated_areas = EXCLUDED.treated_areas, calming_areas = EXCLUDED.calming_areas,
			pain_before = EXCLUDED.pain_before, pain_after = EXCLUDED.pain_after,
			analysis = EXCLUDED.analysis, analysis_tags = EXCLUDED.analysis_tags,
			treatments = EXCLUDED.treatments, treatment_note = EXCLUDED.treatment_note,
			conclusion = EXCLUDED.conclusion, conclusion_tags = EXCLUDED.conclusion_tags,
			attachments = EXCLUDED.attachments,
			version = mobile.session_records.version + 1, updated_at = now()
	`, id, in.SessionID, patientID, therapistID, in.Complaint, in.Cause, in.CauseNote, in.InjuryDuration,
		in.InjuryDurationUnit, nonNil(in.TreatedAreas), nonNil(in.CalmingAreas), in.PainBefore, in.PainAfter,
		in.Analysis, nonNil(in.AnalysisTags), nonNil(in.Treatments), in.TreatmentNote, in.Conclusion,
		nonNil(in.ConclusionTags), string(att))
	if err != nil {
		return nil, err
	}
	saved, err := scanRecord(tx.QueryRow(ctx, recordSelect+` WHERE id = $1`, id))
	if err != nil {
		return nil, err
	}
	return saved, tx.Commit(ctx)
}

func nonNil[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}

// ---------- Layanan & tagihan ----------

func (s *Store) services(ctx context.Context, branchID string) ([]Service, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, name, duration_min, price FROM mobile.services
		WHERE is_active AND (branch_id IS NULL OR branch_id = $1)
		ORDER BY sort_order, name
	`, branchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Service{}
	for rows.Next() {
		var sv Service
		if err := rows.Scan(&sv.ID, &sv.Name, &sv.DurationMin, &sv.Price); err != nil {
			return nil, err
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}

func (s *Store) invoiceForSession(ctx context.Context, sessionID string) (*Invoice, error) {
	if !isUUID(sessionID) {
		return nil, errNotFound
	}
	var inv Invoice
	var items, adj []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, session_id::text, patient_id::text, items, adjustments, status, total, paid_amount, paid_at
		FROM mobile.invoices WHERE session_id = $1
	`, sessionID).Scan(&inv.ID, &inv.SessionID, &inv.PatientID, &items, &adj, &inv.Status, &inv.Total, &inv.PaidAmount, &inv.PaidAt)
	if err != nil {
		return nil, noRows(err)
	}
	if err := json.Unmarshal(items, &inv.Items); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(adj, &inv.Adjustments); err != nil {
		return nil, err
	}
	inv.PaidAt = utc(inv.PaidAt)
	inv.Items, inv.Adjustments = nonNil(inv.Items), nonNil(inv.Adjustments)
	return &inv, nil
}

// utc: kontrak API memakai ISO-8601 UTC (`…Z`); pgx mengembalikan zona lokal server.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return false
			}
		}
	}
	return true
}
