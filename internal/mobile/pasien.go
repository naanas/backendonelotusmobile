package mobile

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// Masuk pasien (UM-04 nomor HP → PS-02 OTP → PS-03 hubungkan/daftar → PS-04 persetujuan → PS-05).
// Rute aplikasi `/pasien/…` ↔ API `/v1/pasien/…`. Pasien hanya melihat datanya sendiri (§7).

const (
	otpTTL           = 5 * time.Minute
	otpResendAfter   = 60 * time.Second
	otpMaxPerHour    = 5
	otpMaxFailures   = 5
	otpLockDuration  = 15 * time.Minute
	linkMaxFailures  = 3
	patientKey       = "patient_account"
	patientTokenKey  = "patient_token"
	patientTokenDays = 180
)

// OTPSender mengirim kode OTP lewat WhatsApp. Penyedia WA belum dipilih; tanpa sender,
// endpoint OTP menjawab 503 agar tidak ada kode yang "terkirim" diam-diam.
type OTPSender interface {
	SendOTP(ctx context.Context, phone, code string) error
}

// LogOTPSender hanya untuk pengembangan: kode ditulis ke log server.
type LogOTPSender struct{}

func (LogOTPSender) SendOTP(_ context.Context, phone, code string) error {
	log.Printf("[otp-dev] %s → %s", phone, code)
	return nil
}

type PatientConsent struct {
	Health        bool    `json:"health"`
	Reminder      bool    `json:"reminder"`
	Promo         bool    `json:"promo"`
	PolicyVersion *string `json:"policy_version"`
}

type PatientAccount struct {
	ID       string         `json:"id"`
	Phone    string         `json:"phone"`
	Patient  *Patient       `json:"patient"`
	Consent  PatientConsent `json:"consent"`
	NextStep string         `json:"next_step"` // link | consent | ready (PasienPhase di aplikasi)

	patientID    *int64
	linkFailures int
	deletionAt   *time.Time
}

// ---------- Store ----------

func (s *Store) otpStatus(ctx context.Context, phone string) (lockedUntil *time.Time, last *time.Time, lastHour int, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT (SELECT locked_until FROM mobile.patient_otp_locks WHERE phone = $1 AND locked_until > now()),
		       (SELECT max(created_at) FROM mobile.patient_otps WHERE phone = $1),
		       (SELECT count(*) FROM mobile.patient_otps WHERE phone = $1 AND created_at > now() - interval '1 hour')
	`, phone).Scan(&lockedUntil, &last, &lastHour)
	return
}

func (s *Store) createOTP(ctx context.Context, phone, code string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(phone+":"+code), bcrypt.MinCost)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Kode lama tidak berlaku lagi begitu kode baru dikirim.
	if _, err := tx.Exec(ctx, `UPDATE mobile.patient_otps SET consumed_at = now() WHERE phone = $1 AND consumed_at IS NULL`, phone); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO mobile.patient_otps (phone, code_hash, expires_at) VALUES ($1, $2, now() + $3::interval)
	`, phone, string(hash), fmt.Sprintf("%d seconds", int(otpTTL.Seconds()))); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

var (
	errOTPLocked  = &errUser{"code", "Terlalu banyak kode salah. Coba lagi dalam 15 menit."}
	errOTPInvalid = &errUser{"code", "Kode salah. Periksa lagi pesan WhatsApp Anda."}
	errOTPExpired = &errUser{"code", "Kode sudah kedaluwarsa. Minta kode baru."}
)

// consumeOTP memeriksa kode terbaru. Salah 5× (lintas kode) → nomor dikunci 15 menit (PS-02).
func (s *Store) consumeOTP(ctx context.Context, phone, code string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM mobile.patient_otp_locks WHERE phone = $1 AND locked_until > now())
	`, phone).Scan(&locked); err != nil {
		return err
	}
	if locked {
		return errOTPLocked
	}
	var id int64
	var hash string
	var expires time.Time
	err = tx.QueryRow(ctx, `
		SELECT id, code_hash, expires_at FROM mobile.patient_otps
		WHERE phone = $1 AND consumed_at IS NULL ORDER BY created_at DESC LIMIT 1 FOR UPDATE
	`, phone).Scan(&id, &hash, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return errOTPExpired
	}
	if err != nil {
		return err
	}
	if time.Now().After(expires) {
		return errOTPExpired
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(phone+":"+code)) != nil {
		var failures int
		if err := tx.QueryRow(ctx, `
			INSERT INTO mobile.patient_otp_locks (phone, failures) VALUES ($1, 1)
			ON CONFLICT (phone) DO UPDATE SET failures = CASE
				WHEN mobile.patient_otp_locks.locked_until IS NOT NULL THEN 1
				ELSE mobile.patient_otp_locks.failures + 1 END, locked_until = NULL
			RETURNING failures
		`, phone).Scan(&failures); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE mobile.patient_otps SET attempts = attempts + 1 WHERE id = $1`, id); err != nil {
			return err
		}
		result := error(errOTPInvalid)
		if failures >= otpMaxFailures {
			if _, err := tx.Exec(ctx, `
				UPDATE mobile.patient_otp_locks SET locked_until = now() + $2::interval WHERE phone = $1
			`, phone, fmt.Sprintf("%d seconds", int(otpLockDuration.Seconds()))); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE mobile.patient_otps SET consumed_at = now() WHERE id = $1`, id); err != nil {
				return err
			}
			result = errOTPLocked
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return result
	}
	if _, err := tx.Exec(ctx, `UPDATE mobile.patient_otps SET consumed_at = now() WHERE id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mobile.patient_otp_locks WHERE phone = $1`, phone); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// loginPatient membuat akun bila nomor baru, lalu token perangkat.
func (s *Store) loginPatient(ctx context.Context, phone, token, device string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mobile.patient_accounts (phone, last_login_at) VALUES ($1, now())
		ON CONFLICT (phone) DO UPDATE SET last_login_at = now(), updated_at = now()
		RETURNING id::text
	`, phone).Scan(&id)
	if err != nil {
		return "", err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO mobile.patient_tokens (account_id, token_hash, device_name, expires_at)
		VALUES ($1, $2, $3, now() + $4::interval)
	`, id, hashToken(token), device, fmt.Sprintf("%d days", patientTokenDays))
	return id, err
}

func (s *Store) patientAccountByToken(ctx context.Context, token string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		UPDATE mobile.patient_tokens t SET last_used_at = now()
		FROM mobile.patient_accounts a
		WHERE t.token_hash = $1 AND (t.expires_at IS NULL OR t.expires_at > now())
		  AND a.id = t.account_id AND a.deletion_requested_at IS NULL
		RETURNING t.account_id::text
	`, hashToken(token)).Scan(&id)
	return id, noRows(err)
}

func (s *Store) patientAccount(ctx context.Context, id, policyVersion string) (*PatientAccount, error) {
	a := PatientAccount{ID: id}
	var health, reminder *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT phone, patient_id, link_failures, consent_health_at, consent_reminder_at, consent_promo, policy_version,
		       deletion_requested_at
		FROM mobile.patient_accounts WHERE id = $1
	`, id).Scan(&a.Phone, &a.patientID, &a.linkFailures, &health, &reminder, &a.Consent.Promo, &a.Consent.PolicyVersion, &a.deletionAt)
	if err != nil {
		return nil, noRows(err)
	}
	a.Consent.Health, a.Consent.Reminder = health != nil, reminder != nil
	if a.patientID != nil {
		if a.Patient, err = s.patient(ctx, *a.patientID); err != nil && !errors.Is(err, errNotFound) {
			return nil, err
		}
	}
	switch {
	case a.Patient == nil:
		a.NextStep = "link"
	case !a.Consent.Health || !a.Consent.Reminder || a.Consent.PolicyVersion == nil || *a.Consent.PolicyVersion != policyVersion:
		// Versi kebijakan baru → diminta setuju ulang (PS-04).
		a.NextStep = "consent"
	default:
		a.NextStep = "ready"
	}
	return &a, nil
}

// LinkCandidate: nama disamarkan sebagian (PS-03), tanpa data lain.
type LinkCandidate struct {
	ID         string `json:"id"`
	MaskedName string `json:"masked_name"`
}

// maskName: "Andi Pratama" → "An** Pr*****".
func maskName(name string) string {
	words := strings.Fields(name)
	for i, w := range words {
		r := []rune(w)
		keep := 2
		if len(r) <= 2 {
			keep = 1
		}
		for j := keep; j < len(r); j++ {
			r[j] = '*'
		}
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// linkCandidates: pasien lama dengan HP sama yang belum terhubung ke akun lain.
func (s *Store) linkCandidates(ctx context.Context, phone string) ([]LinkCandidate, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.nama FROM public.data_pasiens p
		WHERE p.deleted_at IS NULL AND mobile.normalize_phone(p.tlp) = $1
		  AND NOT EXISTS (SELECT 1 FROM mobile.patient_accounts a WHERE a.patient_id = p.id)
		ORDER BY p.nomor
	`, phone)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LinkCandidate, error) {
		var c LinkCandidate
		err := r.Scan(&c.ID, &c.MaskedName)
		c.MaskedName = maskName(c.MaskedName)
		return c, err
	})
}

var errLinkLocked = &errUser{"birth_date", "Data belum bisa dihubungkan. Hubungi klinik untuk menghubungkan data."}

// linkPatient: HP cocok + tanggal lahir benar → terhubung. Gagal 3× → harus lewat klinik (PS-03).
func (s *Store) linkPatient(ctx context.Context, accountID, phone string, patientID *int64, birth time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var failures int
	var linked *int64
	if err := tx.QueryRow(ctx, `
		SELECT link_failures, patient_id FROM mobile.patient_accounts WHERE id = $1 FOR UPDATE
	`, accountID).Scan(&failures, &linked); err != nil {
		return noRows(err)
	}
	if linked != nil {
		return &errUser{"patient_id", "Akun Anda sudah terhubung."}
	}
	if failures >= linkMaxFailures {
		return errLinkLocked
	}
	var match int64
	err = tx.QueryRow(ctx, `
		SELECT p.id FROM public.data_pasiens p
		WHERE p.deleted_at IS NULL AND mobile.normalize_phone(p.tlp) = $1 AND p.ttl = $2
		  AND ($3::bigint IS NULL OR p.id = $3)
		  AND NOT EXISTS (SELECT 1 FROM mobile.patient_accounts a WHERE a.patient_id = p.id)
		ORDER BY p.nomor LIMIT 1
	`, phone, birth, patientID).Scan(&match)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := tx.Exec(ctx, `UPDATE mobile.patient_accounts SET link_failures = link_failures + 1 WHERE id = $1`, accountID); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		if failures+1 >= linkMaxFailures {
			return errLinkLocked
		}
		return &errUser{"birth_date", fmt.Sprintf("Tanggal lahir tidak cocok. Sisa %d percobaan.", linkMaxFailures-failures-1)}
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE mobile.patient_accounts SET patient_id = $2, updated_at = now() WHERE id = $1`, accountID, match); err != nil {
		if pgConstraint(err) != "" {
			return &errUser{"patient_id", "Data ini sudah terhubung ke akun lain. Hubungi klinik."}
		}
		return err
	}
	if err := audit(ctx, tx, actor{Kind: "patient", ID: accountID}, "patient_account.link", "patient", strconv.FormatInt(match, 10), nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) attachPatient(ctx context.Context, accountID string, patientID int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mobile.patient_accounts SET patient_id = $2, updated_at = now() WHERE id = $1 AND patient_id IS NULL
	`, accountID, patientID)
	return err
}

func (s *Store) saveConsent(ctx context.Context, a *PatientAccount, promo bool, version string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		UPDATE mobile.patient_accounts SET consent_health_at = now(), consent_reminder_at = now(),
			consent_promo = $2, policy_version = $3, updated_at = now()
		WHERE id = $1
	`, a.ID, promo, version); err != nil {
		return err
	}
	if a.patientID != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO mobile.patient_notes (patient_id, health_consent_at) VALUES ($1, now())
			ON CONFLICT (patient_id) DO UPDATE SET health_consent_at = coalesce(mobile.patient_notes.health_consent_at, now())
		`, *a.patientID); err != nil {
			return err
		}
	}
	if err := audit(ctx, tx, actor{Kind: "patient", ID: a.ID}, "patient_account.consent", "patient_account", a.ID,
		map[string]any{"promo": promo, "policy_version": version}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PatientSession = jadwal versi pasien (PS-10): tanpa catatan internal front desk.
type PatientSession struct {
	ID            string     `json:"id"`
	ServiceName   string     `json:"service_name"`
	TherapistName string     `json:"therapist_name"`
	BranchID      string     `json:"branch_id"`
	BranchName    string     `json:"branch_name"`
	BranchAddress string     `json:"branch_address"`
	StartAt       time.Time  `json:"start_at"`
	DurationMin   int        `json:"duration_min"`
	Status        string     `json:"status"`
	HomeVisit     *HomeVisit `json:"home_visit"`
}

func (s *Store) patientSessions(ctx context.Context, patientID int64, upcoming bool) ([]PatientSession, error) {
	cond, order := `s.status IN ('awaiting_confirmation','scheduled','arrived','running')`, `s.start_at`
	if !upcoming {
		cond, order = `s.status IN ('done','unpaid','paid','no_show','cancelled')`, `s.start_at DESC`
	}
	rows, err := s.pool.Query(ctx, `
		SELECT s.id::text, sv.name, u.name, b.id, b.name, b.address, s.start_at, s.duration_min, s.status, s.home_visit
		FROM mobile.sessions s
		JOIN mobile.services sv ON sv.id = s.service_id
		JOIN public.users u ON u.id = s.therapist_id
		JOIN mobile.branches b ON b.id = s.branch_id
		WHERE s.patient_id = $1 AND `+cond+` ORDER BY `+order+` LIMIT 50
	`, patientID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PatientSession, error) {
		var ps PatientSession
		var hv *HomeVisit
		err := r.Scan(&ps.ID, &ps.ServiceName, &ps.TherapistName, &ps.BranchID, &ps.BranchName, &ps.BranchAddress,
			&ps.StartAt, &ps.DurationMin, &ps.Status, &hv)
		ps.StartAt, ps.HomeVisit = ps.StartAt.UTC(), hv
		return ps, err
	})
}

// requestDeletion (PS-20): akun app dihapus, rekam medis tetap disimpan klinik; token dicabut.
func (s *Store) requestDeletion(ctx context.Context, accountID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `
		UPDATE mobile.patient_accounts SET deletion_requested_at = now(), updated_at = now() WHERE id = $1
	`, accountID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mobile.patient_tokens WHERE account_id = $1`, accountID); err != nil {
		return err
	}
	if err := audit(ctx, tx, actor{Kind: "patient", ID: accountID}, "patient_account.deletion_request", "patient_account", accountID, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---------- Handler ----------

func otpCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func bindPhone(c *gin.Context, raw string) (string, bool) {
	if !validPhone(raw) {
		badRequest(c, map[string][]string{"phone": {"Nomor HP tidak valid, mis. 0812 3456 7890."}})
		return "", false
	}
	return normalizePhone(raw), true
}

// sendOTP: kirim ulang setelah 60 dtk, maks 5×/jam (PS-02).
func (h *Handler) sendOTP(c *gin.Context, phone string) bool {
	if h.cfg.OTPSender == nil {
		abort(c, http.StatusServiceUnavailable, "server_error", "Pengiriman kode WhatsApp belum tersedia. Hubungi klinik.")
		return false
	}
	ctx := c.Request.Context()
	locked, last, lastHour, err := h.store.otpStatus(ctx, phone)
	if err != nil {
		serverError(c, err)
		return false
	}
	switch {
	case locked != nil:
		abort(c, http.StatusTooManyRequests, "rate_limited", "Terlalu banyak kode salah. Coba lagi dalam 15 menit.")
		return false
	case last != nil && time.Since(*last) < otpResendAfter:
		wait := int((otpResendAfter - time.Since(*last)).Seconds()) + 1
		c.Header("Retry-After", strconv.Itoa(wait))
		abort(c, http.StatusTooManyRequests, "rate_limited", fmt.Sprintf("Tunggu %d detik sebelum kirim ulang kode.", wait))
		return false
	case lastHour >= otpMaxPerHour:
		abort(c, http.StatusTooManyRequests, "rate_limited", "Batas kirim kode tercapai. Coba lagi dalam 1 jam.")
		return false
	}
	code, err := otpCode()
	if err != nil {
		serverError(c, err)
		return false
	}
	if err := h.store.createOTP(ctx, phone, code); err != nil {
		serverError(c, err)
		return false
	}
	if err := h.cfg.OTPSender.SendOTP(ctx, phone, code); err != nil {
		log.Printf("[%s] kirim OTP gagal: %v", ref(c), err)
		abort(c, http.StatusBadGateway, "wa_send_failed", "Pesan WhatsApp gagal terkirim. Coba lagi.")
		return false
	}
	return true
}

// POST /v1/pasien/otp — { phone } → 202 { resend_in, expires_in }
func (h *Handler) requestOTP(c *gin.Context) {
	var req struct {
		Phone string `json:"phone"`
	}
	_ = c.ShouldBindJSON(&req)
	phone, ok := bindPhone(c, req.Phone)
	if !ok || !h.sendOTP(c, phone) {
		return
	}
	data(c, http.StatusAccepted, gin.H{"resend_in": int(otpResendAfter.Seconds()), "expires_in": int(otpTTL.Seconds())})
}

// POST /v1/pasien/otp/verify — { phone, code, device_name } → { token, account }
func (h *Handler) verifyOTP(c *gin.Context) {
	var req struct {
		Phone      string `json:"phone"`
		Code       string `json:"code"`
		DeviceName string `json:"device_name"`
	}
	_ = c.ShouldBindJSON(&req)
	phone, ok := bindPhone(c, req.Phone)
	if !ok {
		return
	}
	if utf8.RuneCountInString(req.Code) != 6 {
		badRequest(c, map[string][]string{"code": {"Masukkan 6 digit kode."}})
		return
	}
	ctx := c.Request.Context()
	if err := h.store.consumeOTP(ctx, phone, req.Code); err != nil {
		if errors.Is(err, errOTPLocked) {
			abort(c, http.StatusTooManyRequests, "rate_limited", errOTPLocked.Message)
			return
		}
		storeError(c, err)
		return
	}
	token, err := newToken()
	if err != nil {
		serverError(c, err)
		return
	}
	device := req.DeviceName
	if device == "" {
		device = "onelotus-pasien"
	}
	id, err := h.store.loginPatient(ctx, phone, token, device)
	if err != nil {
		serverError(c, err)
		return
	}
	acc, err := h.store.patientAccount(ctx, id, h.cfg.PolicyVersion)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, gin.H{"token": token, "account": acc})
}

// requirePatient: token pasien (terpisah dari token staf).
func (h *Handler) requirePatient(c *gin.Context) {
	token := bearer(c)
	id, err := "", errNotFound
	if token != "" {
		id, err = h.store.patientAccountByToken(c.Request.Context(), token)
	}
	if errors.Is(err, errNotFound) {
		abort(c, http.StatusUnauthorized, "auth_expired", "Sesi Anda berakhir. Masuk lagi.")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	acc, err := h.store.patientAccount(c.Request.Context(), id, h.cfg.PolicyVersion)
	if err != nil {
		serverError(c, err)
		return
	}
	c.Set(patientKey, acc)
	c.Set(patientTokenKey, token)
	c.Next()
}

func currentAccount(c *gin.Context) *PatientAccount { return c.MustGet(patientKey).(*PatientAccount) }

// requireLinked: fitur pasien butuh data pasien terhubung dan persetujuan (PS-03, PS-04).
func requireLinked(c *gin.Context) {
	if currentAccount(c).NextStep != "ready" {
		abort(c, http.StatusForbidden, "forbidden", "Lengkapi pendaftaran dan persetujuan data dulu.")
		return
	}
	c.Next()
}

// GET /v1/pasien/me
func (h *Handler) patientMe(c *gin.Context) { data(c, http.StatusOK, currentAccount(c)) }

// GET /v1/pasien/link-candidates
func (h *Handler) patientLinkCandidates(c *gin.Context) {
	acc := currentAccount(c)
	list := []LinkCandidate{}
	if acc.Patient == nil {
		var err error
		if list, err = h.store.linkCandidates(c.Request.Context(), acc.Phone); err != nil {
			serverError(c, err)
			return
		}
	}
	data(c, http.StatusOK, gin.H{"candidates": list, "locked": acc.linkFailures >= linkMaxFailures,
		"attempts_left": max(0, linkMaxFailures-acc.linkFailures)})
}

// POST /v1/pasien/link — { patient_id?, birth_date }
func (h *Handler) patientLink(c *gin.Context) {
	var req struct {
		PatientID *string `json:"patient_id"`
		BirthDate string  `json:"birth_date"`
	}
	_ = c.ShouldBindJSON(&req)
	birth, err := time.ParseInLocation("2006-01-02", req.BirthDate, wib)
	if err != nil {
		badRequest(c, map[string][]string{"birth_date": {"Isi tanggal lahir."}})
		return
	}
	var pid *int64
	if req.PatientID != nil {
		id, err := strconv.ParseInt(*req.PatientID, 10, 64)
		if err != nil {
			badRequest(c, map[string][]string{"patient_id": {"Pilih nama Anda."}})
			return
		}
		pid = &id
	}
	acc := currentAccount(c)
	ctx := c.Request.Context()
	if err := h.store.linkPatient(ctx, acc.ID, acc.Phone, pid, birth); err != nil {
		storeError(c, err)
		return
	}
	h.respondAccount(c, acc.ID)
}

// POST /v1/pasien/register — pasien baru tanpa data lama (PS-03 → form daftar, isian = WB-01).
func (h *Handler) patientRegister(c *gin.Context) {
	acc := currentAccount(c)
	if acc.Patient != nil {
		badRequest(c, map[string][]string{"patient_id": {"Akun Anda sudah terhubung."}})
		return
	}
	var in patientInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	// Nomor HP = nomor yang sudah diverifikasi OTP; konfirmasi bukan-ganda tidak bisa dilewati pasien.
	in.Phone, in.ConfirmNotDuplicate, in.MedicalAlert = acc.Phone, false, nil
	if errs := in.validate(false); errs != nil {
		badRequest(c, errs)
		return
	}
	ctx := c.Request.Context()
	id, err := h.store.createPatient(ctx, &in, actor{Kind: "patient", ID: acc.ID, Ref: ref(c)})
	var dup *errDuplicate
	if errors.As(err, &dup) {
		// Tanpa daftar kandidat: data pasien lain tidak boleh terlihat.
		abort(c, http.StatusConflict, "duplicate_patient", "Data Anda sepertinya sudah ada di klinik. Hubungkan data lama atau hubungi klinik.")
		return
	}
	if err != nil {
		storeError(c, err)
		return
	}
	if err := h.store.attachPatient(ctx, acc.ID, id); err != nil {
		serverError(c, err)
		return
	}
	h.respondAccount(c, acc.ID)
}

// POST /v1/pasien/consent — { health*, reminder*, promo } (PS-04)
func (h *Handler) patientConsent(c *gin.Context) {
	var req PatientConsent
	_ = c.ShouldBindJSON(&req)
	errs := map[string][]string{}
	if !req.Health {
		errs["health"] = []string{"Persetujuan data kesehatan wajib untuk memakai aplikasi."}
	}
	if !req.Reminder {
		errs["reminder"] = []string{"Persetujuan pesan pengingat wajib."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	acc := currentAccount(c)
	if acc.Patient == nil {
		badRequest(c, map[string][]string{"patient_id": {"Hubungkan atau daftarkan data Anda dulu."}})
		return
	}
	if err := h.store.saveConsent(c.Request.Context(), acc, req.Promo, h.cfg.PolicyVersion); err != nil {
		serverError(c, err)
		return
	}
	h.respondAccount(c, acc.ID)
}

func (h *Handler) respondAccount(c *gin.Context, id string) {
	acc, err := h.store.patientAccount(c.Request.Context(), id, h.cfg.PolicyVersion)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, acc)
}

// GET /v1/pasien/sessions?scope=upcoming|past (PS-10)
func (h *Handler) patientSessionList(c *gin.Context) {
	acc := currentAccount(c)
	list, err := h.store.patientSessions(c.Request.Context(), *acc.patientID, c.DefaultQuery("scope", "upcoming") != "past")
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// POST /v1/pasien/logout
func (h *Handler) patientLogout(c *gin.Context) {
	if _, err := h.store.pool.Exec(c.Request.Context(), `DELETE FROM mobile.patient_tokens WHERE token_hash = $1`,
		hashToken(c.GetString(patientTokenKey))); err != nil {
		serverError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}

// POST /v1/pasien/account/deletion-otp → kirim OTP konfirmasi; POST /v1/pasien/account/deletion { code } (PS-20)
func (h *Handler) patientDeletionOTP(c *gin.Context) {
	if h.sendOTP(c, currentAccount(c).Phone) {
		data(c, http.StatusAccepted, gin.H{"resend_in": int(otpResendAfter.Seconds()), "expires_in": int(otpTTL.Seconds())})
	}
}

func (h *Handler) patientDeletion(c *gin.Context) {
	var req struct {
		Code string `json:"code"`
	}
	_ = c.ShouldBindJSON(&req)
	acc := currentAccount(c)
	ctx := c.Request.Context()
	if err := h.store.consumeOTP(ctx, acc.Phone, req.Code); err != nil {
		storeError(c, err)
		return
	}
	if err := h.store.requestDeletion(ctx, acc.ID); err != nil {
		serverError(c, err)
		return
	}
	noContent(c, http.StatusAccepted)
}
