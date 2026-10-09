package mobile

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

// Form intake via QR (WB-01, di aplikasi) → KS-02 "Baru masuk" → verifikasi (KS-04) → pasien.

// intakeLinkPrefix: isi QR KS-02. Dipindai kamera HP → membuka aplikasi One Lotus langsung di form intake;
// dipindai dari dalam aplikasi → kode diambil dari tautan ini.
const intakeLinkPrefix = "onelotus://app/intake/"

const (
	intakeMaxBody        = 8 << 20 // 3 foto yang sudah diperkecil browser + isian
	intakeMaxPhotos      = 3
	intakeMaxPhotoBytes  = 2 << 20
	intakeStaleAfter     = 24 * time.Hour
	intakePerIPPerHour   = 10
	intakeComplaintLimit = 1000
)

// ---------- Model ----------

type IntakeSummary struct {
	ID              string    `json:"id"`
	QueueLabel      string    `json:"queue_label"`
	Name            string    `json:"name"`
	Complaint       string    `json:"complaint"`
	BodyComplete    bool      `json:"body_complete"` // TB & BB terisi
	AttachmentCount int       `json:"attachment_count"`
	Status          string    `json:"status"` // new | processed | discarded
	Stale           bool      `json:"stale"`  // belum diproses > 24 jam
	PatientID       *string   `json:"patient_id"`
	CreatedAt       time.Time `json:"created_at"`
}

type IntakeAttachment struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	SizeBytes   int    `json:"size_bytes"`
}

type IntakeDetail struct {
	IntakeSummary
	BranchID           string             `json:"branch_id"`
	BirthDate          Day                `json:"birth_date"`
	BirthPlace         *string            `json:"birth_place"`
	Gender             string             `json:"gender"`
	Phone              string             `json:"phone"`
	Address            *string            `json:"address"`
	Institution        *string            `json:"institution"`
	Hobby              *string            `json:"hobby"`
	HeightCm           *int               `json:"height_cm"`
	WeightKg           *int               `json:"weight_kg"`
	Cause              *string            `json:"cause"`
	InjuryDuration     *int               `json:"injury_duration"`
	InjuryDurationUnit *string            `json:"injury_duration_unit"`
	DiscardReason      *string            `json:"discard_reason"`
	Attachments        []IntakeAttachment `json:"attachments"`
}

func queueLabel(n int) string { return fmt.Sprintf("A-%02d", n) }

// ---------- Input publik ----------

type intakePhoto struct {
	ContentType string `json:"content_type"`
	Data        string `json:"data"` // base64

	raw []byte
}

type intakeRequest struct {
	ClientID           string        `json:"client_id"`
	Name               string        `json:"name"`
	BirthDate          string        `json:"birth_date"`
	BirthPlace         *string       `json:"birth_place"`
	Gender             string        `json:"gender"`
	Phone              string        `json:"phone"`
	Address            *string       `json:"address"`
	Institution        *string       `json:"institution"`
	Hobby              *string       `json:"hobby"`
	HeightCm           *int          `json:"height_cm"`
	WeightKg           *int          `json:"weight_kg"`
	Complaint          string        `json:"complaint"`
	Cause              *string       `json:"cause"`
	InjuryDuration     *int          `json:"injury_duration"`
	InjuryDurationUnit *string       `json:"injury_duration_unit"`
	HealthConsent      bool          `json:"health_consent"`
	Photos             []intakePhoto `json:"photos"`
	// Honeypot: kolom tersembunyi di form; bot mengisinya, manusia tidak.
	Website string `json:"website"`

	p patientInput
}

var (
	intakeCauses = map[string]bool{"olahraga": true, "jatuh": true, "kerja": true, "kecelakaan": true, "tidak_tahu": true}
	intakeUnits  = map[string]bool{"day": true, "week": true, "month": true}
	photoTypes   = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}
)

// validate memakai aturan KS-04 (identitas, kontak, fisik) + aturan WB-01 (keluhan, penyebab, foto).
// Pesan memakai "Anda" (pasien, §11).
func (r *intakeRequest) validate() map[string][]string {
	r.p = patientInput{
		Name: r.Name, BirthDate: r.BirthDate, BirthPlace: r.BirthPlace, Gender: r.Gender, Phone: r.Phone,
		Address: r.Address, Institution: r.Institution, Hobby: r.Hobby, HeightCm: r.HeightCm, WeightKg: r.WeightKg,
		HealthConsent: r.HealthConsent,
	}
	errs := r.p.validate(true)
	if errs == nil {
		errs = map[string][]string{}
	}
	if _, ok := errs["health_consent"]; ok {
		errs["health_consent"] = []string{"Centang persetujuan data untuk melanjutkan."}
	}
	if _, ok := errs["weight_kg"]; ok {
		errs["weight_kg"] = []string{"Isi dengan angka, mis. 55"}
	}
	if _, ok := errs["height_cm"]; ok {
		errs["height_cm"] = []string{"Isi dengan angka, mis. 162"}
	}
	if !isUUID(strings.ToLower(r.ClientID)) {
		errs["client_id"] = []string{"Muat ulang halaman lalu coba lagi."}
	}
	r.Complaint = strings.TrimSpace(r.Complaint)
	switch n := len([]rune(r.Complaint)); {
	case n == 0:
		errs["complaint"] = []string{"Ceritakan singkat apa yang Anda rasakan."}
	case n > intakeComplaintLimit:
		errs["complaint"] = []string{"Maksimal 1.000 karakter."}
	}
	if r.Cause != nil && !intakeCauses[*r.Cause] {
		errs["cause"] = []string{"Pilih penyebab dari daftar."}
	}
	if r.InjuryDuration != nil && (*r.InjuryDuration < 0 || *r.InjuryDuration > 999) {
		errs["injury_duration"] = []string{"Isi dengan angka, mis. 2"}
	}
	if r.InjuryDurationUnit != nil && !intakeUnits[*r.InjuryDurationUnit] {
		errs["injury_duration_unit"] = []string{"Pilih hari, minggu, atau bulan."}
	}
	if r.InjuryDuration == nil {
		r.InjuryDurationUnit = nil
	}
	if len(r.Photos) > intakeMaxPhotos {
		errs["photos"] = []string{"Maksimal 3 foto."}
	}
	for i := range r.Photos {
		ph := &r.Photos[i]
		raw, err := base64.StdEncoding.DecodeString(ph.Data)
		switch {
		case !photoTypes[ph.ContentType] || err != nil || !looksLikeImage(raw):
			errs["photos"] = []string{"Foto harus berupa gambar JPG atau PNG."}
		case len(raw) > intakeMaxPhotoBytes:
			errs["photos"] = []string{"Ukuran foto terlalu besar (maks 2 MB)."}
		}
		ph.raw = raw
		if err == nil {
			ph.ContentType = http.DetectContentType(raw) // simpan jenis sebenarnya, bukan klaim browser
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// looksLikeImage memeriksa tanda tangan berkas (bukan hanya content type dari browser).
func looksLikeImage(b []byte) bool {
	ct := http.DetectContentType(b)
	return photoTypes[ct]
}

// ---------- Store ----------

type intakeBranch struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
}

func (s *Store) branchByIntakeCode(ctx context.Context, code string) (*intakeBranch, error) {
	var b intakeBranch
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, address FROM mobile.branches WHERE intake_code = $1 AND is_active
	`, code).Scan(&b.ID, &b.Name, &b.Address)
	return &b, noRows(err)
}

// createIntake menyimpan kiriman + nomor antrian harian. client_id sama → kiriman lama dikembalikan.
func (s *Store) createIntake(ctx context.Context, branchID string, r *intakeRequest, policyVersion string) (string, int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback(ctx)

	var id string
	var number int
	err = tx.QueryRow(ctx, `SELECT id::text, queue_number FROM mobile.intake_submissions WHERE client_id = $1`,
		strings.ToLower(r.ClientID)).Scan(&id, &number)
	if err == nil {
		return id, number, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", 0, err
	}
	// Nomor antrian berurutan per cabang per hari (WIB).
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('intake:' || $1))`, branchID); err != nil {
		return "", 0, err
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO mobile.intake_submissions (client_id, branch_id, queue_date, queue_number, name, birth_date, birth_place,
			gender, phone, address, institution, hobby, height_cm, weight_kg, complaint, cause, injury_duration,
			injury_duration_unit, health_consent_at, policy_version)
		SELECT $1, $2, d, coalesce((SELECT max(queue_number) FROM mobile.intake_submissions
		                             WHERE branch_id = $2 AND queue_date = d), 0) + 1,
		       $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, now(), $17
		FROM (SELECT (now() AT TIME ZONE 'Asia/Jakarta')::date AS d) t
		RETURNING id::text, queue_number
	`, strings.ToLower(r.ClientID), branchID, r.p.Name, r.p.birth, r.p.BirthPlace, r.p.Gender, r.p.phone, r.p.Address,
		r.p.Institution, r.p.Hobby, r.p.HeightCm, r.p.WeightKg, r.Complaint, r.Cause, r.InjuryDuration,
		r.InjuryDurationUnit, policyVersion).Scan(&id, &number)
	if pgConstraint(err) == "intake_submissions_client_id_key" {
		// Dua kiriman bersamaan dari form yang sama.
		return "", 0, &errUser{"client_id", "Formulir sudah terkirim. Muat ulang halaman."}
	}
	if err != nil {
		return "", 0, err
	}
	for _, ph := range r.Photos {
		if _, err := tx.Exec(ctx, `
			INSERT INTO mobile.intake_attachments (submission_id, content_type, size_bytes, data) VALUES ($1, $2, $3, $4)
		`, id, ph.ContentType, len(ph.raw), ph.raw); err != nil {
			return "", 0, err
		}
	}
	if err := audit(ctx, tx, actor{Kind: "system", ID: "intake-web"}, "intake.create", "intake", id,
		map[string]any{"branch_id": branchID, "queue_number": number, "photos": len(r.Photos)}); err != nil {
		return "", 0, err
	}
	return id, number, tx.Commit(ctx)
}

const intakeSelect = `
	SELECT i.id::text, i.queue_number, i.name, i.complaint, i.height_cm IS NOT NULL AND i.weight_kg IS NOT NULL,
	       (SELECT count(*) FROM mobile.intake_attachments a WHERE a.submission_id = i.id),
	       i.status, i.patient_id::text, i.created_at,
	       i.branch_id, i.birth_date, i.birth_place, i.gender, i.phone, i.address, i.institution, i.hobby,
	       i.height_cm, i.weight_kg, i.cause, i.injury_duration, i.injury_duration_unit, i.discard_reason
	FROM mobile.intake_submissions i
`

func scanIntake(r pgx.Row) (IntakeDetail, error) {
	var d IntakeDetail
	var birth time.Time
	var phone string
	var number int
	err := r.Scan(&d.ID, &number, &d.Name, &d.Complaint, &d.BodyComplete, &d.AttachmentCount, &d.Status, &d.PatientID,
		&d.CreatedAt, &d.BranchID, &birth, &d.BirthPlace, &d.Gender, &phone, &d.Address, &d.Institution, &d.Hobby,
		&d.HeightCm, &d.WeightKg, &d.Cause, &d.InjuryDuration, &d.InjuryDurationUnit, &d.DiscardReason)
	if err != nil {
		return d, err
	}
	d.QueueLabel, d.BirthDate, d.CreatedAt = queueLabel(number), Day(birth), d.CreatedAt.UTC()
	d.Phone = "0" + strings.TrimPrefix(phone, "62")
	d.Stale = d.Status == "new" && time.Since(d.CreatedAt) > intakeStaleAfter
	d.Attachments = []IntakeAttachment{}
	return d, nil
}

func (s *Store) intakes(ctx context.Context, branchID, status string) ([]IntakeSummary, error) {
	rows, err := s.pool.Query(ctx, intakeSelect+`
		WHERE i.branch_id = $1 AND i.status = $2
		  AND (i.status = 'new' OR i.created_at > now() - interval '7 days')
		ORDER BY i.created_at DESC LIMIT 100
	`, branchID, status)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (IntakeSummary, error) {
		d, err := scanIntake(r)
		return d.IntakeSummary, err
	})
}

func (s *Store) intake(ctx context.Context, id string) (*IntakeDetail, error) {
	if !isUUID(id) {
		return nil, errNotFound
	}
	d, err := scanIntake(s.pool.QueryRow(ctx, intakeSelect+` WHERE i.id = $1`, id))
	if err != nil {
		return nil, noRows(err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, content_type, size_bytes FROM mobile.intake_attachments WHERE submission_id = $1 ORDER BY created_at
	`, id)
	if err != nil {
		return nil, err
	}
	d.Attachments, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (IntakeAttachment, error) {
		var a IntakeAttachment
		return a, r.Scan(&a.ID, &a.ContentType, &a.SizeBytes)
	})
	return &d, err
}

func (s *Store) intakeAttachment(ctx context.Context, submissionID, id string) (string, []byte, error) {
	if !isUUID(id) {
		return "", nil, errNotFound
	}
	var ct string
	var b []byte
	err := s.pool.QueryRow(ctx, `
		SELECT content_type, data FROM mobile.intake_attachments WHERE id = $1 AND submission_id = $2
	`, id, submissionID).Scan(&ct, &b)
	return ct, b, noRows(err)
}

var errIntakeDone = &errUser{"status", "Kiriman ini sudah diproses."}

// processIntake: kasir memverifikasi kiriman → pasien baru (nomor dari server, cek ganda) atau
// digabung ke pasien lama (existingID, dipilih dari sheet pasien ganda). Keluhan awal disimpan di catatan pasien.
func (s *Store) processIntake(ctx context.Context, id string, in *patientInput, existingID *int64, by int64, a actor) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var status, complaint string
	if err := tx.QueryRow(ctx, `SELECT status, complaint FROM mobile.intake_submissions WHERE id = $1 FOR UPDATE`, id).
		Scan(&status, &complaint); err != nil {
		return 0, noRows(err)
	}
	if status != "new" {
		return 0, errIntakeDone
	}
	var patientID int64
	if existingID != nil {
		if err := s.patientActive(ctx, tx, *existingID); err != nil {
			return 0, err
		}
		patientID = *existingID
		// Data lama tidak ditimpa; keluhan awal hanya diisi bila belum ada.
		if _, err := tx.Exec(ctx, `
			INSERT INTO mobile.patient_notes (patient_id, initial_complaint, health_consent_at) VALUES ($1, $2, now())
			ON CONFLICT (patient_id) DO UPDATE SET
				initial_complaint = coalesce(mobile.patient_notes.initial_complaint, EXCLUDED.initial_complaint),
				health_consent_at = coalesce(mobile.patient_notes.health_consent_at, now()), updated_at = now()
		`, patientID, complaint); err != nil {
			return 0, err
		}
	} else {
		if in.InitialComplaint == nil {
			in.InitialComplaint = &complaint
		}
		in.HealthConsent = true // dicentang pasien di WB-01
		if patientID, err = s.createPatientTx(ctx, tx, in, a); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE mobile.intake_submissions SET status = 'processed', patient_id = $2, processed_by = $3, processed_at = now()
		WHERE id = $1
	`, id, patientID, by); err != nil {
		return 0, err
	}
	if err := audit(ctx, tx, a, "intake.process", "intake", id, map[string]any{
		"patient_id": patientID, "merged": existingID != nil,
	}); err != nil {
		return 0, err
	}
	return patientID, tx.Commit(ctx)
}

func (s *Store) discardIntake(ctx context.Context, id, reason string, by int64, a actor) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mobile.intake_submissions SET status = 'discarded', discard_reason = $2, processed_by = $3, processed_at = now()
		WHERE id = $1 AND status = 'new'
	`, id, reason, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errIntakeDone
	}
	return audit(ctx, s.pool, a, "intake.discard", "intake", id, map[string]any{"reason": reason})
}

func (s *Store) intakeCode(ctx context.Context, branchID string, rotate bool, a actor) (string, error) {
	var code string
	var err error
	if rotate {
		err = s.pool.QueryRow(ctx, `
			UPDATE mobile.branches SET intake_code = encode(gen_random_bytes(8), 'hex') WHERE id = $1 RETURNING intake_code
		`, branchID).Scan(&code)
		if err == nil {
			err = audit(ctx, s.pool, a, "branch.intake_code_rotate", "branch", branchID, nil)
		}
	} else {
		err = s.pool.QueryRow(ctx, `
			UPDATE mobile.branches SET intake_code = coalesce(intake_code, encode(gen_random_bytes(8), 'hex'))
			WHERE id = $1 RETURNING intake_code
		`, branchID).Scan(&code)
	}
	return code, noRows(err)
}

// ---------- Pembatas kiriman publik ----------

// ipLimiter: maks n kiriman per IP per jam (cukup untuk satu klinik; antar-instans tidak dibagi).
type ipLimiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
	n    int
}

func newIPLimiter(n int) *ipLimiter { return &ipLimiter{hits: map[string][]time.Time{}, n: n} }

func (l *ipLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.hits[ip][:0]
	for _, t := range l.hits[ip] {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.n {
		l.hits[ip] = kept
		return false
	}
	l.hits[ip] = append(kept, now)
	if len(l.hits) > 10000 { // jaga memori
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) > time.Hour {
				delete(l.hits, k)
			}
		}
	}
	return true
}

// ---------- Handler publik (form intake di aplikasi, tanpa login) ----------

// GET /v1/public/intake/{code} — info cabang untuk judul form.
func (h *Handler) publicIntakeInfo(c *gin.Context) {
	b, err := h.store.branchByIntakeCode(c.Request.Context(), c.Param("code"))
	if errors.Is(err, errNotFound) {
		abort(c, http.StatusNotFound, "not_found", "Kode QR sudah tidak berlaku. Minta QR terbaru ke front desk.")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, gin.H{"branch": gin.H{"name": b.Name, "address": b.Address}, "policy_version": h.cfg.PolicyVersion})
}

// POST /v1/public/intake/{code} → 201 { queue_label, first_name }
func (h *Handler) publicIntakeSubmit(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, intakeMaxBody)
	var req intakeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			badRequest(c, map[string][]string{"photos": {"Ukuran foto terlalu besar. Kurangi jumlah foto."}})
			return
		}
		badRequest(c, map[string][]string{"body": {"Data formulir tidak terbaca. Muat ulang halaman."}})
		return
	}
	ctx := c.Request.Context()
	b, err := h.store.branchByIntakeCode(ctx, c.Param("code"))
	if errors.Is(err, errNotFound) {
		abort(c, http.StatusNotFound, "not_found", "Kode QR sudah tidak berlaku. Minta QR terbaru ke front desk.")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if errs := req.validate(); errs != nil {
		badRequest(c, errs)
		return
	}
	first := strings.Fields(req.p.Name)[0]
	if req.Website != "" {
		// Bot: jawab seolah berhasil, tidak disimpan.
		data(c, http.StatusCreated, gin.H{"queue_label": "A-00", "first_name": first})
		return
	}
	if !h.intakeLimiter.allow(c.ClientIP(), time.Now()) {
		abort(c, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak kiriman dari perangkat ini. Minta bantuan front desk.")
		return
	}
	_, number, err := h.store.createIntake(ctx, b.ID, &req, h.cfg.PolicyVersion)
	if err != nil {
		storeError(c, err)
		return
	}
	data(c, http.StatusCreated, gin.H{"queue_label": queueLabel(number), "first_name": first})
}

// ---------- Handler staf (KS-02) ----------

// GET /v1/intake?branch_id=&status=new
func (h *Handler) listIntakes(c *gin.Context) {
	branchID := c.Query("branch_id")
	if branchID == "" {
		badRequest(c, map[string][]string{"branch_id": {"Cabang wajib diisi."}})
		return
	}
	if !currentUser(c).InBranch(branchID) {
		forbidden(c)
		return
	}
	status := c.DefaultQuery("status", "new")
	if status != "new" && status != "processed" && status != "discarded" {
		badRequest(c, map[string][]string{"status": {"Status tidak dikenal."}})
		return
	}
	list, err := h.store.intakes(c.Request.Context(), branchID, status)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

func (h *Handler) loadIntake(c *gin.Context) (*IntakeDetail, bool) {
	d, err := h.store.intake(c.Request.Context(), strings.ToLower(c.Param("id")))
	if err != nil {
		storeError(c, err)
		return nil, false
	}
	if !currentUser(c).InBranch(d.BranchID) {
		forbidden(c)
		return nil, false
	}
	return d, true
}

// GET /v1/intake/{id}
func (h *Handler) getIntake(c *gin.Context) {
	if d, ok := h.loadIntake(c); ok {
		data(c, http.StatusOK, d)
	}
}

// GET /v1/intake/{id}/attachments/{att} — gambar rontgen (hanya staf cabang, tidak di-cache perantara).
func (h *Handler) getIntakeAttachment(c *gin.Context) {
	d, ok := h.loadIntake(c)
	if !ok {
		return
	}
	ct, b, err := h.store.intakeAttachment(c.Request.Context(), d.ID, strings.ToLower(c.Param("att")))
	if err != nil {
		storeError(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Data(http.StatusOK, ct, b)
}

// POST /v1/intake/{id}/process — isian KS-04 (hasil koreksi kasir) + `existing_patient_id` untuk gabung
// ke pasien lama. Cek ganda sama dengan POST /v1/patients (409 duplicate_patient + kandidat).
func (h *Handler) processIntake(c *gin.Context) {
	var body struct {
		patientInput
		ExistingPatientID *string `json:"existing_patient_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	d, ok := h.loadIntake(c)
	if !ok {
		return
	}
	var existing *int64
	in := &body.patientInput
	if body.ExistingPatientID != nil && *body.ExistingPatientID != "" {
		id, err := strconv.ParseInt(*body.ExistingPatientID, 10, 64)
		if err != nil {
			badRequest(c, map[string][]string{"existing_patient_id": {"Pasien tidak dikenal."}})
			return
		}
		existing = &id
	} else if errs := in.validate(false); errs != nil {
		badRequest(c, errs)
		return
	}
	u := currentUser(c)
	ctx := c.Request.Context()
	pid, err := h.store.processIntake(ctx, d.ID, in, existing, mustID(u.ID), staffActor(c))
	if err != nil {
		patientError(c, err)
		return
	}
	p, err := h.store.patient(ctx, pid)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, p)
}

// POST /v1/intake/{id}/discard — { reason } (isian iseng / ganda / pasien batal).
func (h *Handler) discardIntake(c *gin.Context) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = c.ShouldBindJSON(&req)
	if strings.TrimSpace(req.Reason) == "" {
		badRequest(c, map[string][]string{"reason": {"Alasan wajib diisi."}})
		return
	}
	d, ok := h.loadIntake(c)
	if !ok {
		return
	}
	if err := h.store.discardIntake(c.Request.Context(), d.ID, strings.TrimSpace(req.Reason), mustID(currentUser(c).ID), staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}

// GET /v1/branches/{id}/intake-link · POST /v1/branches/{id}/intake-link/rotate → { code, url }
func (h *Handler) intakeLink(rotate bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		branchID, ok := requireBranch(c)
		if !ok {
			return
		}
		code, err := h.store.intakeCode(c.Request.Context(), branchID, rotate, staffActor(c))
		if err != nil {
			storeError(c, err)
			return
		}
		data(c, http.StatusOK, gin.H{"code": code, "url": intakeLinkPrefix + code})
	}
}
