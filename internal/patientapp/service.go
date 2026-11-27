// Package patientapp: aplikasi pasien (PS-xx): login OTP WhatsApp, penautan data lama, profil, alamat, katalog,
// booking, riwayat sesi versi pasien (tanpa analisa), hapus akun. Tagihan/paket/poin/latihan memakai modul masing-masing.
package patientapp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/auth"
	"github.com/onelotuspt/api/internal/bookings"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/patients"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/sessions"
)

const (
	otpTTL         = 5 * time.Minute
	otpResend      = 60 * time.Second
	otpPerHour     = 5
	otpMaxAttempts = 5
	otpLockout     = 15 * time.Minute
	linkMaxTries   = 3
)

type Service struct {
	d        *app.Deps
	auth     *auth.Service
	patients *patients.Service
	sessions *sessions.Service
	bookings *bookings.Service
	key      []byte // tanda tangan candidate_id
}

func New(d *app.Deps, a *auth.Service, p *patients.Service, s *sessions.Service, b *bookings.Service, secret []byte) *Service {
	return &Service{d: d, auth: a, patients: p, sessions: s, bookings: b, key: secret}
}

func hashOTP(phone, code string) string {
	sum := sha256.Sum256([]byte(phone + ":" + code))
	return hex.EncodeToString(sum[:])
}

func normalize(raw string) (string, error) {
	p, ok := phone.Normalize(raw)
	if !ok || p == "" {
		return "", apperr.Field("phone", "Nomor HP belum lengkap.")
	}
	return p, nil
}

// RequestOTP: kode 6 digit via WhatsApp, berlaku 5 menit; kirim ulang ≥60 dtk; maks 5×/jam (§4).
func (s *Service) RequestOTP(ctx context.Context, rawPhone, purpose string) error {
	p := principal.From(ctx)
	var ph string
	if purpose != "delete_account" { // hapus akun: kode dikirim ke nomor akun
		var err error
		if ph, err = normalize(rawPhone); err != nil {
			return err
		}
	}
	switch purpose {
	case "register":
		// Nomor yang sudah punya akun ber-password diarahkan ke Masuk / Lupa password.
		if acc, err := s.d.Q.GetPatientAccountByPhone(ctx, ph); err == nil && acc.PasswordHash != nil && acc.DeletedAt == nil {
			return apperr.Conflict("conflict", "Nomor ini sudah terdaftar. Silakan masuk, atau pakai Lupa password.")
		} else if err != nil && !app.IsNoRows(err) {
			return err
		}
	case "reset_password":
		if acc, err := s.d.Q.GetPatientAccountByPhone(ctx, ph); app.IsNoRows(err) || (err == nil && acc.DeletedAt != nil) {
			return apperr.Field("phone", "Nomor ini belum terdaftar. Silakan daftar dulu.")
		} else if err != nil {
			return err
		}
	case "change_phone", "delete_account":
		if !p.IsPatient() {
			return apperr.ErrAuthExpired
		}
		if purpose == "delete_account" {
			acc, err := s.d.Q.GetPatientAccount(ctx, p.ID)
			if err != nil {
				return err
			}
			ph = acc.Phone
		}
	default:
		return apperr.Field("purpose", "Tujuan OTP tidak dikenal.")
	}
	now := s.d.Now()
	if last, err := s.d.Q.LatestOtp(ctx, db.LatestOtpParams{Phone: ph, Purpose: purpose}); err == nil {
		if last.Attempts >= otpMaxAttempts && now.Sub(last.CreatedAt) < otpLockout {
			wait := otpLockout - now.Sub(last.CreatedAt)
			return apperr.New(429, "rate_limited", fmt.Sprintf("Terlalu banyak salah. Coba lagi %d menit lagi.", int(wait.Minutes())+1)).
				WithDetails(map[string]any{"retry_after_sec": int(wait.Seconds())})
		}
		if now.Sub(last.CreatedAt) < otpResend {
			wait := otpResend - now.Sub(last.CreatedAt)
			return apperr.New(429, "rate_limited", "Tunggu sebentar sebelum minta kode lagi.").
				WithDetails(map[string]any{"retry_after_sec": int(wait.Seconds()) + 1})
		}
	} else if !app.IsNoRows(err) {
		return err
	}
	if n, err := s.d.Q.OtpSentLastHour(ctx, ph); err != nil {
		return err
	} else if n >= otpPerHour {
		return apperr.New(429, "rate_limited", "Batas kirim kode tercapai. Coba lagi dalam 1 jam.").WithDetails(map[string]any{"retry_after_sec": 3600})
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return err
	}
	code := fmt.Sprintf("%06d", n.Int64())
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.CreateOtp(ctx, db.CreateOtpParams{Phone: ph, Purpose: purpose, CodeHash: hashOTP(ph, code), ExpiresAt: now.Add(otpTTL)}); err != nil {
			return err
		}
		if s.d.OTPDevLog {
			slog.Warn("OTP pasien (dev log)", "phone", ph, "code", code, "purpose", purpose)
		}
		vars, _ := json.Marshal(map[string]string{"kode": code})
		key, rt := "otp", "otp"
		return q.QueueMessage(ctx, db.QueueMessageParams{Channel: db.ChannelWhatsapp, Recipient: ph, TemplateKey: &key, Variables: vars, RelatedType: &rt})
	})
}

// checkOTP: kode benar & belum kedaluwarsa; salah 5× → kunci 15 menit.
func (s *Service) checkOTP(ctx context.Context, q *db.Queries, ph, purpose, code string) error {
	last, err := q.LatestOtp(ctx, db.LatestOtpParams{Phone: ph, Purpose: purpose})
	if app.IsNoRows(err) {
		return apperr.Field("code", "Minta kode dulu.")
	}
	if err != nil {
		return err
	}
	if last.ConsumedAt != nil {
		return apperr.Field("code", "Kode sudah dipakai. Minta kode baru.")
	}
	if s.d.Now().After(last.ExpiresAt) {
		return apperr.Field("code", "Kode kedaluwarsa. Minta kode baru.")
	}
	if last.Attempts >= otpMaxAttempts {
		return apperr.New(429, "rate_limited", "Terlalu banyak salah. Coba lagi 15 menit lagi.")
	}
	if !hmac.Equal([]byte(last.CodeHash), []byte(hashOTP(ph, strings.TrimSpace(code)))) {
		n, err := q.OtpAttempt(ctx, last.ID)
		if err != nil {
			return err
		}
		return apperr.Field("code", fmt.Sprintf("Kode salah. Sisa %d kali.", max(otpMaxAttempts-int(n), 0)))
	}
	return q.ConsumeOtp(ctx, last.ID)
}

type Candidate struct {
	ID         string
	MaskedName string
}

type VerifyResult struct {
	Tokens     *auth.Tokens
	LinkStatus string
	Candidates []Candidate
}

func maskName(name string) string {
	var parts []string
	for _, w := range strings.Fields(name) {
		r := []rune(w)
		keep := min(2, len(r))
		parts = append(parts, string(r[:keep])+strings.Repeat("*", len(r)-keep))
	}
	return strings.Join(parts, " ")
}

func (s *Service) sign(account, patient uuid.UUID) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(account.String() + "|" + patient.String()))
	return patient.String() + "." + hex.EncodeToString(m.Sum(nil))[:32]
}

func (s *Service) candidate(account uuid.UUID, id string) (uuid.UUID, bool) {
	pid, _, ok := strings.Cut(id, ".")
	if !ok {
		return uuid.Nil, false
	}
	u, err := uuid.Parse(pid)
	if err != nil || !hmac.Equal([]byte(s.sign(account, u)), []byte(id)) {
		return uuid.Nil, false
	}
	return u, true
}

const verifyTTL = 15 * time.Minute

// VerifyCode: cek kode OTP daftar / lupa password lebih dulu (layar langsung memvalidasi kode, baru meminta
// password). Kode hangus setelah benar; hasilnya token verifikasi bertanda tangan, berlaku 15 menit.
func (s *Service) VerifyCode(ctx context.Context, rawPhone, purpose, code string) (string, time.Time, error) {
	ph, err := normalize(rawPhone)
	if err != nil {
		return "", time.Time{}, err
	}
	if purpose != "register" && purpose != "reset_password" {
		return "", time.Time{}, apperr.Field("purpose", "Tujuan kode tidak dikenal.")
	}
	if err := s.checkOTP(ctx, s.d.Q, ph, purpose, code); err != nil {
		return "", time.Time{}, err
	}
	exp := s.d.Now().Add(verifyTTL)
	return s.verifyToken(ph, purpose, exp), exp, nil
}

func (s *Service) verifyToken(ph, purpose string, exp time.Time) string {
	payload := fmt.Sprintf("%s|%s|%d", ph, purpose, exp.Unix())
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("otp-verify|" + payload))
	return fmt.Sprintf("%d.%s", exp.Unix(), hex.EncodeToString(m.Sum(nil)))
}

// checkVerifyToken: token dari VerifyCode untuk nomor & tujuan yang sama dan belum kedaluwarsa.
func (s *Service) checkVerifyToken(ph, purpose, token string) error {
	expStr, _, ok := strings.Cut(strings.TrimSpace(token), ".")
	var unix int64
	if ok {
		_, err := fmt.Sscan(expStr, &unix)
		ok = err == nil
	}
	exp := time.Unix(unix, 0)
	if !ok || !hmac.Equal([]byte(s.verifyToken(ph, purpose, exp)), []byte(strings.TrimSpace(token))) {
		return apperr.Field("verification_token", "Verifikasi nomor tidak valid. Minta kode baru.")
	}
	if s.d.Now().After(exp) {
		return apperr.Field("verification_token", "Verifikasi nomor kedaluwarsa. Minta kode baru.")
	}
	return nil
}

// Register: daftar akun pasien = token verifikasi (purpose=register) + password baru (§4, sejak migrasi 011).
// Nomor yang pernah login OTP (akun tanpa password) boleh mendaftar untuk membuat password.
func (s *Service) Register(ctx context.Context, rawPhone, verification, password, deviceID, platform string) (*VerifyResult, error) {
	ph, err := normalize(rawPhone)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(deviceID) == "" {
		return nil, apperr.Field("device_id", "device_id wajib.")
	}
	if err := validPassword(password); err != nil {
		return nil, err
	}
	if acc, err := s.d.Q.GetPatientAccountByPhone(ctx, ph); err == nil && acc.PasswordHash != nil && acc.DeletedAt == nil {
		return nil, apperr.Conflict("conflict", "Nomor ini sudah terdaftar. Silakan masuk, atau pakai Lupa password.")
	}
	if err := s.checkVerifyToken(ph, "register", verification); err != nil {
		return nil, err
	}
	hash, err := authn.HashPassword(password)
	if err != nil {
		return nil, err
	}
	out := &VerifyResult{}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		acc, err := q.CreatePatientAccountWithPassword(ctx, db.CreatePatientAccountWithPasswordParams{Phone: ph, PasswordHash: &hash})
		if err != nil {
			return err
		}
		if err := s.startSession(ctx, q, acc, deviceID, platform, out); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "register", ObjectType: "patient_account", ObjectID: acc.ID.String(),
			ActorType: "patient", ActorID: &acc.ID, PatientID: acc.PatientID})
	})
	return out, err
}

var errPatientLogin = apperr.New(401, "auth_invalid", "Nomor HP atau password salah.")

// Login: nomor HP + password; kunci 5 menit setelah 5× salah (sama dengan staf).
func (s *Service) Login(ctx context.Context, rawPhone, password, deviceID, platform string) (*VerifyResult, error) {
	ph, err := normalize(rawPhone)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(deviceID) == "" {
		return nil, apperr.Field("device_id", "device_id wajib.")
	}
	acc, err := s.d.Q.GetPatientAccountByPhone(ctx, ph)
	if app.IsNoRows(err) || (err == nil && acc.DeletedAt != nil) {
		authn.BurnTime(password)
		return nil, errPatientLogin
	}
	if err != nil {
		return nil, err
	}
	if acc.PasswordHash == nil {
		// Akun lama (login OTP) belum punya password.
		return nil, apperr.New(401, "auth_invalid", "Akun ini belum punya password. Pakai Lupa password untuk membuatnya.")
	}
	now := s.d.Now()
	if acc.LockedUntil != nil && acc.LockedUntil.After(now) {
		return nil, apperr.Locked(int(acc.LockedUntil.Sub(now).Seconds()) + 1)
	}
	ok, rehash := authn.CheckPassword(*acc.PasswordHash, password)
	if !ok {
		locked, err := s.d.Q.PatientLoginFailure(ctx, acc.ID)
		if err != nil {
			return nil, err
		}
		if locked != nil && locked.After(now) {
			return nil, apperr.Locked(int(locked.Sub(now).Seconds()) + 1)
		}
		return nil, errPatientLogin
	}
	if rehash {
		if h, err := authn.HashPassword(password); err == nil {
			_ = s.d.Q.RehashPatientPassword(ctx, db.RehashPatientPasswordParams{ID: acc.ID, PasswordHash: &h})
		}
	}
	out := &VerifyResult{}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.PatientLoginSuccess(ctx, acc.ID); err != nil {
			return err
		}
		if err := s.startSession(ctx, q, acc, deviceID, platform, out); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "login", ObjectType: "patient_account", ObjectID: acc.ID.String(),
			ActorType: "patient", ActorID: &acc.ID, PatientID: acc.PatientID})
	})
	return out, err
}

// ResetPassword: lupa password = token verifikasi (purpose=reset_password) + password baru; semua sesi dicabut.
func (s *Service) ResetPassword(ctx context.Context, rawPhone, verification, password string) error {
	ph, err := normalize(rawPhone)
	if err != nil {
		return err
	}
	if err := validPassword(password); err != nil {
		return err
	}
	acc, err := s.d.Q.GetPatientAccountByPhone(ctx, ph)
	if app.IsNoRows(err) || (err == nil && acc.DeletedAt != nil) {
		return apperr.Field("phone", "Nomor ini belum terdaftar. Silakan daftar dulu.")
	}
	if err != nil {
		return err
	}
	if err := s.checkVerifyToken(ph, "reset_password", verification); err != nil {
		return err
	}
	hash, err := authn.HashPassword(password)
	if err != nil {
		return err
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.SetPatientPassword(ctx, db.SetPatientPasswordParams{ID: acc.ID, PasswordHash: &hash}); err != nil {
			return err
		}
		if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypePatient, SubjectID: acc.ID}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "password_reset", ObjectType: "patient_account", ObjectID: acc.ID.String(),
			ActorType: "patient", ActorID: &acc.ID, PatientID: acc.PatientID})
	})
}

func validPassword(pw string) error {
	if len([]rune(pw)) < 8 {
		return apperr.Field("password", "Password minimal 8 karakter.")
	}
	if len(pw) > 72 {
		return apperr.Field("password", "Password terlalu panjang.")
	}
	return nil
}

// startSession: token + status penautan ke data pasien lama (nomor HP cocok) untuk layar Hubungkan (PS-03).
func (s *Service) startSession(ctx context.Context, q *db.Queries, acc db.PatientAccount, deviceID, platform string, out *VerifyResult) error {
	var err error
	if out.Tokens, err = s.auth.IssueSession(ctx, q, authn.SubjectPatient, acc.ID, auth.LoginInput{DeviceID: deviceID, Platform: platform}); err != nil {
		return err
	}
	out.LinkStatus = "linked"
	if acc.PatientID != nil {
		return nil
	}
	matches, err := q.PatientsByPhone(ctx, &acc.Phone)
	if err != nil {
		return err
	}
	var free []db.PatientsByPhoneRow
	for _, m := range matches {
		if linked, err := q.PatientLinkedTo(ctx, &m.ID); err != nil {
			return err
		} else if !linked {
			free = append(free, m)
		}
	}
	switch len(free) {
	case 0:
		out.LinkStatus = "not_found"
	case 1:
		out.LinkStatus = "needs_confirmation"
	default:
		out.LinkStatus = "multiple_matches"
	}
	for _, m := range free {
		out.Candidates = append(out.Candidates, Candidate{ID: s.sign(acc.ID, m.ID), MaskedName: maskName(m.Name)})
	}
	return nil
}

func (s *Service) account(ctx context.Context) (db.PatientAccount, error) {
	p := principal.From(ctx)
	if !p.IsPatient() {
		return db.PatientAccount{}, apperr.Forbidden("Endpoint ini khusus pasien.")
	}
	return s.d.Q.GetPatientAccount(ctx, p.ID)
}

// Link: tautkan akun ke data pasien lama dengan konfirmasi tanggal lahir (maks 3× salah).
func (s *Service) Link(ctx context.Context, candidateID *string, birth time.Time) (*patients.Detail, error) {
	acc, err := s.account(ctx)
	if err != nil {
		return nil, err
	}
	if acc.PatientID != nil {
		return nil, apperr.Conflict("conflict", "Akun sudah terhubung dengan data pasien.")
	}
	if acc.LinkFailedAttempts >= linkMaxTries {
		return nil, apperr.New(423, "account_locked", "Data belum cocok 3×. Hubungi klinik untuk menghubungkan akun.")
	}
	matches, err := s.d.Q.PatientsByPhone(ctx, &acc.Phone)
	if err != nil {
		return nil, err
	}
	var target uuid.UUID
	switch {
	case candidateID != nil && *candidateID != "":
		id, ok := s.candidate(acc.ID, *candidateID)
		if !ok {
			return nil, apperr.Field("candidate_id", "Pilihan tidak valid.")
		}
		target = id
	case len(matches) == 1:
		target = matches[0].ID
	default:
		return nil, apperr.Field("candidate_id", "Pilih data Anda.")
	}
	var bd *time.Time
	for _, m := range matches {
		if m.ID == target {
			bd = m.BirthDate
		}
	}
	if bd == nil || bd.Year() != birth.Year() || bd.Month() != birth.Month() || bd.Day() != birth.Day() {
		n, err := s.d.Q.LinkFailed(ctx, acc.ID)
		if err != nil {
			return nil, err
		}
		return nil, errMismatch(n)
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if linked, err := q.PatientLinkedTo(ctx, &target); err != nil {
			return err
		} else if linked {
			return apperr.Conflict("conflict", "Data ini sudah terhubung ke akun lain. Hubungi klinik.")
		}
		if err := q.LinkPatientAccount(ctx, db.LinkPatientAccountParams{ID: acc.ID, PatientID: &target}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "link", ObjectType: "patient_account", ObjectID: acc.ID.String(), PatientID: &target})
	})
	if err != nil {
		return nil, err
	}
	pt, err := s.d.Q.GetPatient(ctx, target)
	if err != nil {
		return nil, err
	}
	out := &patients.Detail{Patient: pt}
	if c, err := s.d.Q.LatestConsent(ctx, target); err == nil {
		out.Consent = &c
	}
	return out, nil
}

func errMismatch(n int32) error {
	left := linkMaxTries - int(n)
	if left <= 0 {
		return apperr.New(423, "account_locked", "Data belum cocok 3×. Hubungi klinik untuk menghubungkan akun.")
	}
	return apperr.Field("birth_date", fmt.Sprintf("Tanggal lahir belum cocok. Sisa %d kali.", left))
}

// Register: pasien baru dari aplikasi (HP = nomor akun, persetujuan wajib).
func (s *Service) RegisterPatient(ctx context.Context, in patients.Input) (*patients.Detail, error) {
	acc, err := s.account(ctx)
	if err != nil {
		return nil, err
	}
	if acc.PatientID != nil {
		return nil, apperr.Conflict("conflict", "Akun sudah terhubung dengan data pasien.")
	}
	in.Phone = acc.Phone
	if in.Consent == nil {
		return nil, apperr.Field("consent", "Setujui kebijakan privasi dulu.")
	}
	in.ForceCreate = false
	if err := s.patients.Validate(&in); err != nil {
		return nil, err
	}
	var out *patients.Detail
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		// Nomor HP sama dengan pasien lama → arahkan ke penautan.
		if m, err := q.PatientsByPhone(ctx, &acc.Phone); err != nil {
			return err
		} else if len(m) > 0 {
			return apperr.Conflict("duplicate_patient", "Nomor HP ini sudah terdaftar. Hubungkan data lama Anda.").
				WithDetails(map[string]any{"link_status": "needs_confirmation"})
		}
		d, err := s.patients.CreateTx(ctx, q, in, "patient_app")
		if err != nil {
			return err
		}
		if err := q.LinkPatientAccount(ctx, db.LinkPatientAccountParams{ID: acc.ID, PatientID: &d.Patient.ID}); err != nil {
			return err
		}
		out = d
		return nil
	})
	return out, err
}

// ---- data pasien tertaut ----

// Me: id pasien tertaut; belum tertaut → 409 agar aplikasi membuka alur tautkan/daftar.
func Me(ctx context.Context) (uuid.UUID, error) {
	p := principal.From(ctx)
	if !p.IsPatient() {
		return uuid.Nil, apperr.Forbidden("Endpoint ini khusus pasien.")
	}
	if p.PatientID == nil {
		return uuid.Nil, apperr.Conflict("conflict", "Hubungkan akun dengan data pasien dulu.").WithDetails(map[string]any{"reason": "not_linked"})
	}
	return *p.PatientID, nil
}

func (s *Service) Profile(ctx context.Context) (*patients.Detail, error) {
	id, err := Me(ctx)
	if err != nil {
		return nil, err
	}
	pt, err := s.d.Q.GetPatient(ctx, id)
	if err != nil {
		return nil, err
	}
	out := &patients.Detail{Patient: pt}
	if c, err := s.d.Q.LatestConsent(ctx, id); err == nil {
		out.Consent = &c
	}
	return out, nil
}

type ProfileInput struct {
	Name             *string
	BirthPlace       *string
	Address          *string
	HeightCm         *int
	WeightKg         *float64
	Occupation       *string
	Hobby            *string
	EmergencyContact *map[string]any
	PromoOptIn       *bool
}

func (s *Service) UpdateProfile(ctx context.Context, in ProfileInput) (*patients.Detail, error) {
	id, err := Me(ctx)
	if err != nil {
		return nil, err
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		pt, err := q.GetPatientForUpdate(ctx, id)
		if err != nil {
			return err
		}
		params := db.UpdatePatientProfileParams{ID: id, Name: pt.Name, BirthPlace: pt.BirthPlace, Address: pt.Address, HeightCm: pt.HeightCm,
			WeightKg: pt.WeightKg, Occupation: pt.Occupation, Hobby: pt.Hobby, EmergencyContact: pt.EmergencyContact, PromoOptIn: pt.PromoOptIn}
		f := map[string]string{}
		if in.Name != nil {
			n := strings.Join(strings.Fields(*in.Name), " ")
			if l := len([]rune(n)); l < 2 || l > 100 {
				f["name"] = "Nama 2–100 karakter."
			}
			params.Name = n
		}
		if in.BirthPlace != nil {
			params.BirthPlace = in.BirthPlace
		}
		if in.Address != nil {
			params.Address = in.Address
		}
		if in.HeightCm != nil {
			if *in.HeightCm < 50 || *in.HeightCm > 250 {
				f["height_cm"] = "Tinggi badan 50–250 cm."
			}
			h := int16(*in.HeightCm)
			params.HeightCm = &h
		}
		if in.WeightKg != nil {
			if *in.WeightKg < 2 || *in.WeightKg > 300 {
				f["weight_kg"] = "Berat badan 2–300 kg."
			}
			var w pgtype.Numeric
			_ = w.Scan(strconv.FormatFloat(*in.WeightKg, 'f', 1, 64))
			params.WeightKg = w
		}
		if in.Occupation != nil {
			params.Occupation = in.Occupation
		}
		if in.Hobby != nil {
			params.Hobby = in.Hobby
		}
		if in.EmergencyContact != nil {
			raw, _ := json.Marshal(*in.EmergencyContact)
			params.EmergencyContact = raw
		}
		if in.PromoOptIn != nil {
			params.PromoOptIn = *in.PromoOptIn
		}
		if len(f) > 0 {
			return apperr.Validation(f)
		}
		if _, err := q.UpdatePatientProfile(ctx, params); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "update_profile", ObjectType: "patient", ObjectID: id.String(), PatientID: &id})
	})
	if err != nil {
		return nil, err
	}
	return s.Profile(ctx)
}

// ChangePhone: nomor baru dikonfirmasi OTP (purpose change_phone dikirim ke nomor baru).
func (s *Service) ChangePhone(ctx context.Context, rawPhone, code string) error {
	id, err := Me(ctx)
	if err != nil {
		return err
	}
	p := principal.From(ctx)
	ph, err := normalize(rawPhone)
	if err != nil {
		return err
	}
	if err := s.checkOTP(ctx, s.d.Q, ph, "change_phone", code); err != nil {
		return err
	}
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if _, err := q.GetPatientAccountByPhone(ctx, ph); err == nil {
			return apperr.Field("phone", "Nomor ini sudah dipakai akun lain.")
		}
		if err := q.SetAccountPhone(ctx, db.SetAccountPhoneParams{ID: p.ID, Phone: ph}); err != nil {
			return err
		}
		if err := q.SetPatientPhone(ctx, db.SetPatientPhoneParams{ID: id, Phone: &ph}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "change_phone", ObjectType: "patient", ObjectID: id.String(), PatientID: &id})
	})
}

func (s *Service) Consent(ctx context.Context, in *patients.ConsentInput) (*db.LatestConsentRow, error) {
	id, err := Me(ctx)
	if err != nil {
		return nil, err
	}
	if in != nil {
		if !in.HealthData || strings.TrimSpace(in.PolicyVersion) == "" {
			return nil, apperr.Field("health_data", "Persetujuan pengolahan data kesehatan wajib.")
		}
		if err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
			return s.patients.InsertConsent(ctx, q, id, *in, "patient_app")
		}); err != nil {
			return nil, err
		}
	}
	c, err := s.d.Q.LatestConsent(ctx, id)
	if app.IsNoRows(err) {
		return nil, nil
	}
	return &c, err
}

// ---- alamat ----

type AddressInput struct {
	Label, Address string
	Lat, Lng       float64
	Landmark       *string
	IsDefault      bool
}

// InServiceArea: alamat dalam jangkauan home visit salah satu cabang (home_visit_max_km; kosong = dilayani).
func (s *Service) InServiceArea(ctx context.Context, lat, lng float64) bool {
	bs, err := s.d.Q.ActiveBranches(ctx)
	if err != nil {
		return false
	}
	for _, b := range bs {
		max, ok := numeric(b.HomeVisitMaxKm)
		if !ok || sessions.Haversine(b.Lat, b.Lng, lat, lng) <= max {
			return true
		}
	}
	return false
}

func numeric(n pgtype.Numeric) (float64, bool) {
	if !n.Valid {
		return 0, false
	}
	f, err := n.Float64Value()
	return f.Float64, err == nil && f.Valid
}

func (s *Service) Addresses(ctx context.Context) ([]db.PatientAddress, error) {
	id, err := Me(ctx)
	if err != nil {
		return nil, err
	}
	return s.d.Q.ListPatientAddresses(ctx, id)
}

func (in *AddressInput) validate() error {
	f := map[string]string{}
	in.Label, in.Address = strings.TrimSpace(in.Label), strings.TrimSpace(in.Address)
	if in.Label == "" {
		in.Label = "Rumah"
	}
	if in.Address == "" {
		f["address"] = "Isi alamat."
	}
	if in.Lat < -90 || in.Lat > 90 || in.Lng < -180 || in.Lng > 180 || (in.Lat == 0 && in.Lng == 0) {
		f["lat"] = "Tandai lokasi di peta."
	}
	if len(f) > 0 {
		return apperr.Validation(f)
	}
	return nil
}

func (s *Service) SaveAddress(ctx context.Context, addrID *uuid.UUID, in AddressInput) (db.PatientAddress, error) {
	var out db.PatientAddress
	id, err := Me(ctx)
	if err != nil {
		return out, err
	}
	if err := in.validate(); err != nil {
		return out, err
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		var err error
		if addrID == nil {
			out, err = q.CreatePatientAddress(ctx, db.CreatePatientAddressParams{PatientID: id, Label: in.Label, Address: in.Address,
				Lat: in.Lat, Lng: in.Lng, Landmark: in.Landmark, IsDefault: in.IsDefault})
		} else {
			out, err = q.UpdatePatientAddress(ctx, db.UpdatePatientAddressParams{ID: *addrID, PatientID: id, Label: in.Label, Address: in.Address,
				Lat: in.Lat, Lng: in.Lng, Landmark: in.Landmark, IsDefault: in.IsDefault})
		}
		if app.IsNoRows(err) {
			return apperr.NotFound("Alamat tidak ditemukan.")
		}
		if err != nil {
			return err
		}
		if out.IsDefault {
			return q.ClearDefaultAddress(ctx, db.ClearDefaultAddressParams{PatientID: id, ID: out.ID})
		}
		return nil
	})
	return out, err
}

func (s *Service) DeleteAddress(ctx context.Context, addrID uuid.UUID) error {
	id, err := Me(ctx)
	if err != nil {
		return err
	}
	n, err := s.d.Q.DeletePatientAddress(ctx, db.DeletePatientAddressParams{ID: addrID, PatientID: id})
	if err == nil && n == 0 {
		return apperr.NotFound("Alamat tidak ditemukan.")
	}
	return err
}

// ---- booking ----

type BookingInput struct {
	ServiceID, BranchID uuid.UUID
	LocationType        string
	AddressID           *uuid.UUID
	TherapistID         *uuid.UUID
	Start               time.Time
	Note                *string
}

func (s *Service) Bookings(ctx context.Context, scope string) ([]bookings.Item, error) {
	id, err := Me(ctx)
	if err != nil {
		return nil, err
	}
	all, err := s.bookings.ForPatient(ctx, id)
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	var out []bookings.Item
	for _, b := range all {
		upcoming := b.RequestedStart.After(now) && b.Status != db.BookingStatusCancelled && b.Status != db.BookingStatusRejected &&
			b.Status != db.BookingStatusExpired
		if (scope == "past") != upcoming {
			out = append(out, b)
		}
	}
	return out, nil
}

func (s *Service) CreateBooking(ctx context.Context, in BookingInput) (db.Booking, error) {
	id, err := Me(ctx)
	if err != nil {
		return db.Booking{}, err
	}
	var addr map[string]any
	if in.LocationType == "home_visit" {
		if in.AddressID == nil {
			return db.Booking{}, apperr.Field("address_id", "Pilih alamat home visit.")
		}
		a, err := s.d.Q.GetPatientAddress(ctx, db.GetPatientAddressParams{ID: *in.AddressID, PatientID: id})
		if app.IsNoRows(err) {
			return db.Booking{}, apperr.Field("address_id", "Alamat tidak ditemukan.")
		}
		if err != nil {
			return db.Booking{}, err
		}
		addr = map[string]any{"text": a.Address, "lat": a.Lat, "lng": a.Lng, "landmark": a.Landmark}
		// Di luar jangkauan cabang → tolak sekarang (bukan menunggu ditolak front desk).
		if br, err := s.d.Q.GetBranch(ctx, in.BranchID); err == nil {
			if _, _, inArea := sessions.TransportEstimate(br, a.Lat, a.Lng); !inArea {
				return db.Booking{}, apperr.Field("address_id", "Alamat di luar jangkauan home visit cabang ini.")
			}
		}
	}
	// TODO(workshop): DP booking (booking_rules.dp_required) & voucher/poin di booking (§18 no. 6).
	return s.bookings.Create(ctx, bookings.CreateInput{Source: db.BookingSourcePatientApp, BranchID: in.BranchID, PatientID: &id,
		ServiceID: in.ServiceID, LocationType: in.LocationType, Address: addr, Start: in.Start, Note: in.Note, PreferredStaffID: in.TherapistID})
}

// deadline: batas ubah/batal dari booking_rules.reschedule_deadline ("18:00 H-1").
func (s *Service) deadline(ctx context.Context, start time.Time) time.Time {
	var r struct {
		Deadline string `json:"reschedule_deadline"`
	}
	_, _ = s.d.ConfigValue(ctx, "booking_rules", &r)
	hm, daysPart, _ := strings.Cut(r.Deadline, " H-")
	days, err := strconv.Atoi(daysPart)
	t, err2 := time.Parse("15:04", hm)
	if err != nil || err2 != nil {
		return start
	}
	d := start.In(sessions.Jakarta).AddDate(0, 0, -days)
	return time.Date(d.Year(), d.Month(), d.Day(), t.Hour(), t.Minute(), 0, 0, sessions.Jakarta)
}

func (s *Service) ownBooking(ctx context.Context, q *db.Queries, id uuid.UUID) (db.Booking, error) {
	pid, err := Me(ctx)
	if err != nil {
		return db.Booking{}, err
	}
	b, err := q.GetBookingForUpdate(ctx, id)
	if app.IsNoRows(err) || (err == nil && (b.PatientID == nil || *b.PatientID != pid)) {
		return b, apperr.NotFound("Jadwal tidak ditemukan.")
	}
	return b, err
}

// changeBooking: reschedule (start != nil) atau batal. Booking yang sudah jadi sesi: sesinya dibatalkan.
func (s *Service) changeBooking(ctx context.Context, id uuid.UUID, start *time.Time, reason string) (bookings.Item, error) {
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		b, err := s.ownBooking(ctx, q, id)
		if err != nil {
			return err
		}
		switch b.Status {
		case db.BookingStatusPending, db.BookingStatusProposed, db.BookingStatusAccepted:
		default:
			return apperr.Conflict("invalid_transition", "Jadwal ini tidak bisa diubah.")
		}
		cur := b.RequestedStart
		if b.Status == db.BookingStatusProposed && b.ProposedStart != nil {
			cur = *b.ProposedStart
		}
		if s.d.Now().After(s.deadline(ctx, cur)) {
			return apperr.Conflict("invalid_transition", "Sudah lewat batas waktu ubah jadwal. Hubungi klinik.")
		}
		if b.SessionID != nil {
			ses, err := q.GetSessionForUpdate(ctx, *b.SessionID)
			if err != nil {
				return err
			}
			if ses.Status == db.SessionStatusScheduled || ses.Status == db.SessionStatusPendingConfirmation {
				r := "Dibatalkan pasien: " + reason
				if _, err := q.SetSessionStatus(ctx, db.SetSessionStatusParams{ID: ses.ID, Status: db.SessionStatusCancelled, Reason: &r, At: ptr(s.d.Now())}); err != nil {
					return err
				}
				if err := app.Audit(ctx, q, app.AuditEntry{Action: "session_status", ObjectType: "session", ObjectID: ses.ID.String(),
					Meta: map[string]any{"from": ses.Status, "to": db.SessionStatusCancelled, "reason": r}}); err != nil {
					return err
				}
				// Sesi lama batal: tagihannya yang belum dibayar ikut batal. DP booking hanya bila batal total
				// (reschedule tetap memakai DP yang sama).
				var dp *uuid.UUID
				if start == nil {
					dp = &b.ID
				}
				if err := app.VoidOpenInvoices(ctx, q, &ses.ID, dp, b.PatientID, b.BranchID, r); err != nil {
					return err
				}
			}
		}
		if start == nil && b.SessionID == nil {
			// Booking belum jadi sesi dibatalkan: tagihan DP yang belum dibayar ikut batal.
			if err := app.VoidOpenInvoices(ctx, q, nil, &b.ID, b.PatientID, b.BranchID, "Dibatalkan pasien: "+reason); err != nil {
				return err
			}
		}
		if start != nil {
			if !start.After(s.d.Now()) {
				return apperr.Field("start", "Pilih jam yang akan datang.")
			}
			if _, err := q.SetBookingStatus(ctx, db.SetBookingStatusParams{ID: id, Status: db.BookingStatusPending}); err != nil {
				return err
			}
			if err := q.RescheduleBooking(ctx, db.RescheduleBookingParams{ID: id, RequestedStart: *start}); err != nil {
				return err
			}
		} else if _, err := q.SetBookingStatus(ctx, db.SetBookingStatusParams{ID: id, Status: db.BookingStatusCancelled, Reason: &reason}); err != nil {
			return err
		}
		cashiers, err := q.StaffIDsWithRole(ctx, db.StaffIDsWithRoleParams{Role: db.StaffRoleCashier, BranchID: &b.BranchID})
		if err != nil {
			return err
		}
		title := "Pasien membatalkan jadwal"
		if start != nil {
			title = "Pasien mengubah jadwal"
		}
		if err := notify.Staff(ctx, q, cashiers, notify.Message{Type: "booking.new", Title: title, Body: reason,
			DeepLink: "onelotus://bookings/" + id.String(), Data: map[string]any{"booking_id": id}}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: map[bool]string{true: "reschedule", false: "cancel"}[start != nil],
			ObjectType: "booking", ObjectID: id.String(), PatientID: b.PatientID, BranchID: &b.BranchID, Meta: map[string]any{"reason": reason}})
	})
	if err != nil {
		return bookings.Item{}, err
	}
	pid, _ := Me(ctx)
	all, err := s.bookings.ForPatient(ctx, pid)
	if err != nil {
		return bookings.Item{}, err
	}
	for _, b := range all {
		if b.ID == id {
			return b, nil
		}
	}
	return bookings.Item{}, apperr.NotFound("Jadwal tidak ditemukan.")
}

func (s *Service) Reschedule(ctx context.Context, id uuid.UUID, start time.Time) (bookings.Item, error) {
	return s.changeBooking(ctx, id, &start, "jadwal diubah pasien")
}

func (s *Service) CancelBooking(ctx context.Context, id uuid.UUID, reason string) (bookings.Item, error) {
	if strings.TrimSpace(reason) == "" {
		return bookings.Item{}, apperr.Field("reason", "Tulis alasan pembatalan.")
	}
	return s.changeBooking(ctx, id, nil, strings.TrimSpace(reason))
}

func ptr[T any](v T) *T { return &v }

// ---- hapus akun ----

func (s *Service) DeleteAccount(ctx context.Context, code string) (time.Time, error) {
	acc, err := s.account(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if err := s.checkOTP(ctx, s.d.Q, acc.Phone, "delete_account", code); err != nil {
		return time.Time{}, err
	}
	at := s.d.Now()
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.DeletePatientAccount(ctx, acc.ID); err != nil {
			return err
		}
		if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypePatient, SubjectID: acc.ID}); err != nil {
			return err
		}
		// TODO(workshop): retensi & penghapusan data medis sesuai kebijakan klinik / UU PDP (§18 no. 9).
		return app.Audit(ctx, q, app.AuditEntry{Action: "account_deletion", ObjectType: "patient_account", ObjectID: acc.ID.String(), PatientID: acc.PatientID})
	})
	return at, err
}
