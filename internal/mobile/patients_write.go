package mobile

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

// ---------- Tambah / edit pasien (KS-04, PS-03 daftar baru) ----------

type patientInput struct {
	Name             string   `json:"name"`
	BirthDate        string   `json:"birth_date"`
	BirthPlace       *string  `json:"birth_place"`
	Gender           string   `json:"gender"`
	Phone            string   `json:"phone"`
	Address          *string  `json:"address"`
	HomeLat          *float64 `json:"home_lat"`
	HomeLng          *float64 `json:"home_lng"`
	EmergencyContact *string  `json:"emergency_contact"`
	HeightCm         *int     `json:"height_cm"`
	WeightKg         *int     `json:"weight_kg"`
	Institution      *string  `json:"institution"`
	Hobby            *string  `json:"hobby"`
	ReferralSource   *string  `json:"referral_source"`
	InitialComplaint *string  `json:"initial_complaint"`
	MedicalAlert     *string  `json:"medical_alert"`
	HealthConsent    bool     `json:"health_consent"`
	// Kasir sudah melihat sheet pasien ganda dan memilih "tetap buat baru".
	ConfirmNotDuplicate bool `json:"confirm_not_duplicate"`

	birth time.Time
	phone string // 62xxxxxxxxx
}

var (
	nameRe  = regexp.MustCompile(`^[\p{L}][\p{L} .,'-]*$`)
	phoneRe = regexp.MustCompile(`^(\+?62|0)8\d+$`)
)

// normalizePhone → 62xxxxxxxxx; sama dengan mobile.normalize_phone() di database.
func normalizePhone(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	switch {
	case d == "":
		return ""
	case strings.HasPrefix(d, "0"):
		return "62" + d[1:]
	case strings.HasPrefix(d, "8"):
		return "62" + d
	}
	return d
}

// validPhone: format Indonesia 08… / +62…, 10–14 digit (KS-04).
func validPhone(raw string) bool {
	compact := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(raw))
	digits := strings.TrimPrefix(compact, "+")
	return phoneRe.MatchString(compact) && len(digits) >= 10 && len(digits) <= 14
}

// validate mengikuti aturan KS-04. [requireConsent] untuk pasien baru.
func (in *patientInput) validate(requireConsent bool) map[string][]string {
	errs := map[string][]string{}
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	if n := utf8.RuneCountInString(in.Name); n < 2 || n > 100 || !nameRe.MatchString(in.Name) {
		errs["name"] = []string{"Nama 2–100 huruf."}
	}
	if d, err := time.ParseInLocation("2006-01-02", in.BirthDate, wib); err != nil {
		errs["birth_date"] = []string{"Isi tanggal lahir."}
	} else if now := time.Now().In(wib); d.After(now) {
		errs["birth_date"] = []string{"Tanggal lahir tidak boleh di masa depan."}
	} else if d.Before(now.AddDate(-120, 0, 0)) {
		errs["birth_date"] = []string{"Periksa tahun lahir (umur maksimal 120)."}
	} else {
		in.birth = d
	}
	if in.Gender != "L" && in.Gender != "P" {
		errs["gender"] = []string{"Pilih jenis kelamin."}
	}
	if !validPhone(in.Phone) {
		errs["phone"] = []string{"Nomor HP tidak valid, mis. 0812 3456 7890."}
	} else {
		in.phone = normalizePhone(in.Phone)
	}
	if in.HeightCm != nil && (*in.HeightCm < 50 || *in.HeightCm > 250) {
		errs["height_cm"] = []string{"Tinggi badan 50–250 cm."}
	}
	if in.WeightKg != nil && (*in.WeightKg < 2 || *in.WeightKg > 300) {
		errs["weight_kg"] = []string{"Berat badan harus angka 2–300, mis. 58."}
	}
	if (in.HomeLat == nil) != (in.HomeLng == nil) {
		errs["home_lat"] = []string{"Titik peta belum lengkap."}
	}
	if requireConsent && !in.HealthConsent {
		errs["health_consent"] = []string{"Pasien perlu menyetujui penggunaan data kesehatan."}
	}
	for _, f := range []**string{&in.BirthPlace, &in.Address, &in.EmergencyContact, &in.Institution, &in.Hobby,
		&in.ReferralSource, &in.InitialComplaint, &in.MedicalAlert} {
		*f = trimPtr(*f)
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// DuplicateCandidate ditampilkan di sheet pasien ganda (§12.4 duplicate_patient).
type DuplicateCandidate struct {
	ID        string `json:"id"`
	Number    int64  `json:"number"`
	Name      string `json:"name"`
	BirthDate *Day   `json:"birth_date"`
	Match     string `json:"match"` // phone | name_birth_date
}

type errDuplicate struct{ candidates []DuplicateCandidate }

func (e *errDuplicate) Error() string { return "duplicate patient" }

// duplicates: pasien aktif dengan HP sama, atau nama + tanggal lahir sama (KS-04).
func (s *Store) duplicates(ctx context.Context, q querier, in *patientInput, exceptID int64) ([]DuplicateCandidate, error) {
	rows, err := q.Query(ctx, `
		SELECT id::text, nomor, nama, ttl,
		       CASE WHEN mobile.normalize_phone(tlp) = $1 THEN 'phone' ELSE 'name_birth_date' END
		FROM public.data_pasiens
		WHERE deleted_at IS NULL AND id <> $4
		  AND (mobile.normalize_phone(tlp) = $1 OR (lower(nama) = lower($2) AND ttl = $3))
		ORDER BY nomor LIMIT 5
	`, in.phone, in.Name, in.birth, exceptID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DuplicateCandidate, error) {
		var d DuplicateCandidate
		var birth *time.Time
		err := r.Scan(&d.ID, &d.Number, &d.Name, &birth, &d.Match)
		if birth != nil {
			day := Day(*birth)
			d.BirthDate = &day
		}
		return d, err
	})
}

// nextPatientNumber: nomor pasien dibuat server (KS-02/KS-04), bukan max+1 di HP.
// Dikunci advisory lock transaksi agar dua kasir tidak mendapat nomor yang sama.
func nextPatientNumber(ctx context.Context, tx pgx.Tx) (int64, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('public.data_pasiens.nomor'))`); err != nil {
		return 0, err
	}
	var n int64
	err := tx.QueryRow(ctx, `SELECT coalesce(max(nomor), 0) + 1 FROM public.data_pasiens`).Scan(&n)
	return n, err
}

// dash: kolom NOT NULL di skema Laravel lama diisi "-" seperti data lama.
func dash(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

func (s *Store) savePatientNotes(ctx context.Context, tx pgx.Tx, id int64, in *patientInput, consent bool) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO mobile.patient_notes (patient_id, medical_alert, emergency_contact, referral_source,
			initial_complaint, home_lat, home_lng, health_consent_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, CASE WHEN $8 THEN now() END, now())
		ON CONFLICT (patient_id) DO UPDATE SET
			medical_alert = EXCLUDED.medical_alert, emergency_contact = EXCLUDED.emergency_contact,
			referral_source = EXCLUDED.referral_source,
			initial_complaint = coalesce(EXCLUDED.initial_complaint, mobile.patient_notes.initial_complaint),
			home_lat = EXCLUDED.home_lat, home_lng = EXCLUDED.home_lng,
			health_consent_at = coalesce(mobile.patient_notes.health_consent_at, EXCLUDED.health_consent_at),
			updated_at = now()
	`, id, in.MedicalAlert, in.EmergencyContact, in.ReferralSource, in.InitialComplaint, in.HomeLat, in.HomeLng, consent)
	return err
}

// createPatient menyimpan pasien baru di tabel lama (dipakai bersama Laravel) + data tambahan di mobile.
func (s *Store) createPatient(ctx context.Context, in *patientInput, a actor) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	id, err := s.createPatientTx(ctx, tx, in, a)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

// createPatientTx = createPatient di dalam transaksi pemanggil (dipakai juga verifikasi intake KS-02).
func (s *Store) createPatientTx(ctx context.Context, tx pgx.Tx, in *patientInput, a actor) (int64, error) {
	number, err := nextPatientNumber(ctx, tx)
	if err != nil {
		return 0, err
	}
	// Cek ganda setelah kunci nomor agar dua kasir yang menyimpan pasien sama bersamaan tetap tertangkap.
	if !in.ConfirmNotDuplicate {
		dups, err := s.duplicates(ctx, tx, in, 0)
		if err != nil {
			return 0, err
		}
		if len(dups) > 0 {
			return 0, &errDuplicate{dups}
		}
	}
	var id int64
	// Laravel menyimpan timestamp tanpa zona dalam waktu lokal (WIB).
	err = tx.QueryRow(ctx, `
		INSERT INTO public.data_pasiens (nomor, nama, ttl, tempat_lahir, tlp, alamat, gender, instansi, hobi, tb, bb,
		                                 created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now() AT TIME ZONE 'Asia/Jakarta', now() AT TIME ZONE 'Asia/Jakarta')
		RETURNING id
	`, number, in.Name, in.birth, in.BirthPlace, in.phone0(), dash(in.Address), in.Gender, dash(in.Institution),
		in.Hobby, in.HeightCm, in.WeightKg).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := s.savePatientNotes(ctx, tx, id, in, in.HealthConsent); err != nil {
		return 0, err
	}
	if err := audit(ctx, tx, a, "patient.create", "patient", strconv.FormatInt(id, 10), map[string]any{
		"number": number, "confirm_not_duplicate": in.ConfirmNotDuplicate,
	}); err != nil {
		return 0, err
	}
	return id, nil
}

// phone0: disimpan dengan awalan 0 seperti data lama (0812…).
func (in *patientInput) phone0() string {
	if strings.HasPrefix(in.phone, "62") {
		return "0" + in.phone[2:]
	}
	return in.phone
}

func (s *Store) updatePatient(ctx context.Context, id int64, in *patientInput, a actor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var before map[string]any
	if err := tx.QueryRow(ctx, `
		SELECT jsonb_build_object('name', nama, 'birth_date', ttl, 'phone', tlp, 'address', alamat, 'gender', gender,
		       'birth_place', tempat_lahir, 'institution', instansi, 'hobby', hobi, 'height_cm', tb, 'weight_kg', bb)
		FROM public.data_pasiens WHERE id = $1 AND deleted_at IS NULL FOR UPDATE
	`, id).Scan(&before); err != nil {
		return noRows(err)
	}
	if !in.ConfirmNotDuplicate {
		dups, err := s.duplicates(ctx, tx, in, id)
		if err != nil {
			return err
		}
		if len(dups) > 0 {
			return &errDuplicate{dups}
		}
	}
	_, err = tx.Exec(ctx, `
		UPDATE public.data_pasiens SET nama = $2, ttl = $3, tempat_lahir = $4, tlp = $5, alamat = $6, gender = $7,
			instansi = $8, hobi = $9, tb = $10, bb = $11, updated_at = now() AT TIME ZONE 'Asia/Jakarta'
		WHERE id = $1
	`, id, in.Name, in.birth, in.BirthPlace, in.phone0(), dash(in.Address), in.Gender, dash(in.Institution),
		in.Hobby, in.HeightCm, in.WeightKg)
	if err != nil {
		return err
	}
	if err := s.savePatientNotes(ctx, tx, id, in, in.HealthConsent); err != nil {
		return err
	}
	if err := audit(ctx, tx, a, "patient.update", "patient", strconv.FormatInt(id, 10), map[string]any{"before": before}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// setPatientArchived: arsip = soft delete Laravel (deleted_at), data tetap tersimpan.
func (s *Store) setPatientArchived(ctx context.Context, id int64, archive bool, a actor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if archive {
		var upcoming int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM mobile.sessions
			WHERE patient_id = $1 AND status IN ('awaiting_confirmation','scheduled','arrived','running')
		`, id).Scan(&upcoming); err != nil {
			return err
		}
		if upcoming > 0 {
			return &errUser{"patient_id", "Pasien masih punya " + strconv.Itoa(upcoming) + " jadwal aktif. Batalkan atau selesaikan dulu."}
		}
	}
	tag, err := tx.Exec(ctx, `
		UPDATE public.data_pasiens SET deleted_at = CASE WHEN $2 THEN now() AT TIME ZONE 'Asia/Jakarta' END
		WHERE id = $1 AND (deleted_at IS NULL) = $2
	`, id, archive)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	action := "patient.restore"
	if archive {
		action = "patient.archive"
	}
	if err := audit(ctx, tx, a, action, "patient", strconv.FormatInt(id, 10), nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---------- Handler ----------

func bindPatient(c *gin.Context, requireConsent bool) (*patientInput, bool) {
	var in patientInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return nil, false
	}
	if errs := in.validate(requireConsent); errs != nil {
		badRequest(c, errs)
		return nil, false
	}
	return &in, true
}

// patientError: 409 duplicate_patient membawa kandidat untuk sheet pasien ganda.
func patientError(c *gin.Context, err error) {
	var dup *errDuplicate
	if errors.As(err, &dup) {
		c.AbortWithStatusJSON(http.StatusConflict, apiError{
			Code: "duplicate_patient", Message: "Pasien dengan data ini sudah ada.", Ref: ref(c), Candidates: dup.candidates,
		})
		return
	}
	storeError(c, err)
}

// POST /v1/patients — kasir/owner (KS-04). Nomor pasien dibuat server.
func (h *Handler) createPatient(c *gin.Context) {
	in, ok := bindPatient(c, true)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	id, err := h.store.createPatient(ctx, in, staffActor(c))
	if err != nil {
		patientError(c, err)
		return
	}
	p, err := h.store.patient(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusCreated, p)
}

// PUT /v1/patients/{id} — kasir/owner. Nomor pasien baca-saja.
func (h *Handler) updatePatient(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		notFound(c)
		return
	}
	in, ok := bindPatient(c, false)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if err := h.store.updatePatient(ctx, id, in, staffActor(c)); err != nil {
		patientError(c, err)
		return
	}
	p, err := h.store.patient(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, p)
}

// POST /v1/patients/{id}/archive (kasir/owner) · POST /v1/patients/{id}/restore (owner, OW-03)
func (h *Handler) archivePatient(archive bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil {
			notFound(c)
			return
		}
		if err := h.store.setPatientArchived(c.Request.Context(), id, archive, staffActor(c)); err != nil {
			storeError(c, err)
			return
		}
		noContent(c, http.StatusNoContent)
	}
}
