// Package auth: login staf, refresh token, logout, ganti password, lupa password (backend-spec §4).
package auth

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/principal"
)

type Service struct {
	d     *app.Deps
	cache principalCache
}

func New(d *app.Deps) *Service {
	return &Service{d: d, cache: principalCache{m: map[uuid.UUID]cached{}}}
}

type Tokens struct {
	Access             string
	AccessExpiresAt    time.Time
	Refresh            string
	RefreshExpiresAt   time.Time
	MustChangePassword bool
}

type LoginInput struct {
	Username, Password, DeviceID, DeviceName, Platform, AppVersion string
}

var errLogin = apperr.ErrAuthInvalid

// NormalUsername: huruf kecil tanpa spasi. Username lama di Laravel MySQL ditulis "Terapis Weni"; di Supabase
// "terapisweni". Staf boleh mengetik keduanya.
func NormalUsername(u string) string {
	return strings.ToLower(strings.Join(strings.Fields(u), ""))
}

func (s *Service) LoginStaff(ctx context.Context, in LoginInput) (*Tokens, error) {
	username := NormalUsername(in.Username)
	if username == "" || in.Password == "" {
		return nil, apperr.Validation(map[string]string{"username": "Isi username dan password."})
	}
	if strings.TrimSpace(in.DeviceID) == "" {
		return nil, apperr.Field("device_id", "device_id wajib diisi.")
	}
	st, err := s.d.Q.GetStaffByUsername(ctx, username)
	if app.IsNoRows(err) {
		authn.BurnTime(in.Password) // samakan waktu respons dengan password salah
		_ = s.auditLogin(ctx, nil, username, false, "unknown_user")
		return nil, errLogin
	}
	if err != nil {
		return nil, err
	}
	if st.LockedUntil != nil && st.LockedUntil.After(s.d.Now()) {
		return nil, apperr.Locked(int(st.LockedUntil.Sub(s.d.Now()).Seconds()) + 1)
	}
	ok, rehash := authn.CheckPassword(st.PasswordHash, in.Password)
	if !ok {
		lockedUntil, err := s.d.Q.RecordLoginFailure(ctx, st.ID)
		if err != nil {
			return nil, err
		}
		_ = s.auditLogin(ctx, &st.ID, username, false, "wrong_password")
		if lockedUntil != nil && lockedUntil.After(s.d.Now()) {
			return nil, apperr.Locked(int(lockedUntil.Sub(s.d.Now()).Seconds()) + 1)
		}
		return nil, errLogin
	}
	if st.Status != db.RecordStatusActive {
		return nil, apperr.ErrInactive
	}
	if rehash {
		if h, err := authn.HashPassword(in.Password); err == nil {
			if err := s.d.Q.RehashStaffPassword(ctx, db.RehashStaffPasswordParams{ID: st.ID, PasswordHash: h}); err != nil {
				return nil, err
			}
		}
	}
	var tok *Tokens
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.RecordLoginSuccess(ctx, st.ID); err != nil {
			return err
		}
		t, err := s.newSession(ctx, q, authn.SubjectStaff, st.ID, in)
		if err != nil {
			return err
		}
		t.MustChangePassword = st.MustChangePassword
		tok = t
		return app.Audit(ctx, q, app.AuditEntry{Action: "login", ObjectType: "staff", ObjectID: st.ID.String(),
			ActorType: "staff", ActorID: &st.ID, Meta: map[string]any{"device_name": in.DeviceName, "platform": in.Platform}})
	})
	return tok, err
}

func (s *Service) auditLogin(ctx context.Context, staffID *uuid.UUID, username string, ok bool, reason string) error {
	return app.Audit(ctx, s.d.Q, app.AuditEntry{Action: "login_failed", ObjectType: "staff",
		ActorType: "public", ActorID: staffID, Meta: map[string]any{"username": username, "reason": reason, "ok": ok}})
}

// IssueSession: sesi refresh baru untuk subjek (dipakai login pasien OTP).
func (s *Service) IssueSession(ctx context.Context, q *db.Queries, subjectType string, subjectID uuid.UUID, in LoginInput) (*Tokens, error) {
	return s.newSession(ctx, q, subjectType, subjectID, in)
}

func (s *Service) newSession(ctx context.Context, q *db.Queries, subjectType string, subjectID uuid.UUID, in LoginInput) (*Tokens, error) {
	refresh, hash, err := authn.NewRefreshToken()
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	refreshExp := now.Add(authn.RefreshTTL)
	var platform *string
	if in.Platform != "" {
		platform = &in.Platform
	}
	sid, err := q.CreateAuthSession(ctx, db.CreateAuthSessionParams{
		SubjectType: db.SubjectType(subjectType), SubjectID: subjectID, RefreshTokenHash: hash,
		DeviceID: in.DeviceID, DeviceName: nonEmpty(in.DeviceName), Platform: platform,
		AppVersion: nonEmpty(in.AppVersion), ExpiresAt: refreshExp,
	})
	if err != nil {
		return nil, err
	}
	access, accessExp, err := s.d.Signer.Access(subjectType, subjectID, sid)
	if err != nil {
		return nil, err
	}
	return &Tokens{Access: access, AccessExpiresAt: accessExp, Refresh: refresh, RefreshExpiresAt: refreshExp}, nil
}

// Refresh menukar refresh token (rotasi). Token lama yang dipakai ulang → semua sesi subjek dicabut.
func (s *Service) Refresh(ctx context.Context, refresh string) (*Tokens, error) {
	hash := authn.HashToken(strings.TrimSpace(refresh))
	sess, err := s.d.Q.GetAuthSessionByRefresh(ctx, hash)
	if app.IsNoRows(err) {
		// Token yang sudah dirotasi dipakai lagi → kemungkinan dicuri: cabut semua sesi subjek.
		if old, err := s.d.Q.GetAuthSessionByPreviousRefresh(ctx, hash); err == nil {
			_ = s.d.Q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: old.SubjectType, SubjectID: old.SubjectID})
			s.cache.forget(old.SubjectID)
			_ = app.Audit(ctx, s.d.Q, app.AuditEntry{Action: "refresh_reuse_detected", ObjectType: string(old.SubjectType),
				ObjectID: old.SubjectID.String(), ActorType: "system"})
		}
		return nil, apperr.ErrAuthExpired
	}
	if err != nil {
		return nil, err
	}
	if sess.RevokedAt != nil {
		// Dipakai ulang setelah dicabut/rotasi gagal → anggap dicuri.
		_ = s.d.Q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: sess.SubjectType, SubjectID: sess.SubjectID})
		s.cache.forget(sess.SubjectID)
		return nil, apperr.ErrAuthExpired
	}
	if !sess.ExpiresAt.After(s.d.Now()) {
		return nil, apperr.ErrAuthExpired
	}
	mustChange := false
	if sess.SubjectType == db.SubjectTypeStaff {
		st, err := s.d.Q.GetStaffByID(ctx, sess.SubjectID)
		if err != nil {
			return nil, apperr.ErrAuthExpired
		}
		if st.Status != db.RecordStatusActive {
			return nil, apperr.ErrInactive
		}
		mustChange = st.MustChangePassword
	} else if acc, err := s.d.Q.GetPatientAccount(ctx, sess.SubjectID); err != nil || acc.DeletedAt != nil {
		return nil, apperr.ErrAuthExpired
	}
	newRefresh, newHash, err := authn.NewRefreshToken()
	if err != nil {
		return nil, err
	}
	exp := s.d.Now().Add(authn.RefreshTTL)
	if _, err := s.d.Q.RotateAuthSession(ctx, db.RotateAuthSessionParams{NewHash: newHash, ExpiresAt: exp, ID: sess.ID, OldHash: hash}); err != nil {
		if app.IsNoRows(err) {
			return nil, apperr.ErrAuthExpired
		}
		return nil, err
	}
	access, accessExp, err := s.d.Signer.Access(string(sess.SubjectType), sess.SubjectID, sess.ID)
	if err != nil {
		return nil, err
	}
	return &Tokens{Access: access, AccessExpiresAt: accessExp, Refresh: newRefresh, RefreshExpiresAt: exp, MustChangePassword: mustChange}, nil
}

func (s *Service) Logout(ctx context.Context) error {
	p := principal.From(ctx)
	if p == nil {
		return apperr.ErrAuthExpired
	}
	s.cache.forget(p.ID)
	return s.d.Q.RevokeAuthSession(ctx, p.SessionID)
}

func validNewPassword(pw string) *apperr.Error {
	if len([]rune(pw)) < 8 {
		return apperr.Field("new_password", "Minimal 8 karakter.")
	}
	return nil
}

// FirstLogin (UM-05 langkah 1): ganti password sementara. Sesi perangkat ini tetap, token baru diterbitkan.
func (s *Service) FirstLogin(ctx context.Context, newPassword string) (*Tokens, error) {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return nil, apperr.Forbidden("")
	}
	if e := validNewPassword(newPassword); e != nil {
		return nil, e
	}
	st, err := s.d.Q.GetStaffByID(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if ok, _ := authn.CheckPassword(st.PasswordHash, newPassword); ok {
		return nil, apperr.Field("new_password", "Password baru harus beda dari password sementara.")
	}
	hash, err := authn.HashPassword(newPassword)
	if err != nil {
		return nil, err
	}
	var tok *Tokens
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.SetStaffPassword(ctx, db.SetStaffPasswordParams{ID: st.ID, PasswordHash: hash, MustChangePassword: false}); err != nil {
			return err
		}
		if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypeStaff, SubjectID: st.ID, ExceptID: &p.SessionID}); err != nil {
			return err
		}
		if err := q.RevokeAuthSession(ctx, p.SessionID); err != nil {
			return err
		}
		t, err := s.newSession(ctx, q, authn.SubjectStaff, st.ID, LoginInput{DeviceID: deviceID(ctx, p)})
		if err != nil {
			return err
		}
		tok = t
		return app.Audit(ctx, q, app.AuditEntry{Action: "password_change", ObjectType: "staff", ObjectID: st.ID.String(), Meta: map[string]any{"first_login": true}})
	})
	s.cache.forget(st.ID)
	return tok, err
}

// ChangePassword (UM-12): sesi di perangkat lain dicabut.
func (s *Service) ChangePassword(ctx context.Context, oldPw, newPw string) error {
	p := principal.From(ctx)
	if !p.IsStaff() {
		return apperr.Forbidden("")
	}
	st, err := s.d.Q.GetStaffByID(ctx, p.ID)
	if err != nil {
		return err
	}
	if ok, _ := authn.CheckPassword(st.PasswordHash, oldPw); !ok {
		return apperr.Field("old_password", "Password lama salah.")
	}
	if e := validNewPassword(newPw); e != nil {
		return e
	}
	if oldPw == newPw {
		return apperr.Field("new_password", "Password baru harus beda dari password lama.")
	}
	hash, err := authn.HashPassword(newPw)
	if err != nil {
		return err
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := q.SetStaffPassword(ctx, db.SetStaffPasswordParams{ID: st.ID, PasswordHash: hash, MustChangePassword: false}); err != nil {
			return err
		}
		if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypeStaff, SubjectID: st.ID, ExceptID: &p.SessionID}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "password_change", ObjectType: "staff", ObjectID: st.ID.String()})
	})
	s.cache.forget(st.ID)
	return err
}

// Forgot (UM-06): buat approval password_reset untuk owner. Respons selalu sama (tidak membocorkan username).
func (s *Service) Forgot(ctx context.Context, username, note string) error {
	st, err := s.d.Q.GetStaffByUsername(ctx, NormalUsername(username))
	if app.IsNoRows(err) || (err == nil && st.Status != db.RecordStatusActive) {
		return nil
	}
	if err != nil {
		return err
	}
	pending, err := s.d.Q.PendingApprovalExists(ctx, db.PendingApprovalExistsParams{Type: db.ApprovalTypePasswordReset, SubjectID: st.ID})
	if err != nil || pending {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"staff_name": st.Name, "username": st.Username, "note": strings.TrimSpace(note)})
	return s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		id, err := q.CreateApproval(ctx, db.CreateApprovalParams{Type: db.ApprovalTypePasswordReset, SubjectType: "staff",
			SubjectID: st.ID, Payload: payload, RequestedBy: &st.ID})
		if err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "password_reset_request", ObjectType: "approval", ObjectID: id.String(),
			ActorType: "public", ActorID: &st.ID})
	})
}

func nonEmpty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

func deviceID(ctx context.Context, p *principal.Principal) string {
	if p.DeviceID != "" {
		return p.DeviceID
	}
	if m := principal.MetaFrom(ctx); m.DeviceID != "" {
		return m.DeviceID
	}
	return "unknown"
}

// ---- Principal dari token akses (peran dibaca dari DB, cache 60 dtk agar nonaktif cepat berlaku) ----

type cached struct {
	at        time.Time
	staff     db.Staff
	roles     []db.ListStaffRolesRow
	sessionOK map[uuid.UUID]bool
}

type principalCache struct {
	mu sync.Mutex
	m  map[uuid.UUID]cached
}

func (c *principalCache) forget(id uuid.UUID) {
	c.mu.Lock()
	delete(c.m, id)
	c.mu.Unlock()
}

// Authenticate membuat Principal dari klaim JWT. branchHeader = X-Branch-Id (boleh kosong).
func (s *Service) Authenticate(ctx context.Context, claims *authn.Claims, branchHeader string) (*principal.Principal, error) {
	subID, err := uuid.Parse(claims.Subject)
	if err != nil {
		return nil, apperr.ErrAuthExpired
	}
	sid, err := uuid.Parse(claims.SessionID)
	if err != nil {
		return nil, apperr.ErrAuthExpired
	}
	if claims.Type == authn.SubjectPatient {
		// Sesi & akun dimuat sekaligus (satu kali bolak-balik ke database) — dipanggil di setiap request pasien.
		var sess db.AuthSession
		var acc db.PatientAccount
		var sessErr, accErr error
		if err := s.d.Q.Pipeline(ctx,
			func(q *db.Queries) { sess, sessErr = q.GetActiveAuthSession(ctx, sid) },
			func(q *db.Queries) { acc, accErr = q.GetPatientAccount(ctx, subID) },
		); err != nil {
			return nil, apperr.ErrAuthExpired
		}
		if sessErr != nil || sess.SubjectID != subID {
			return nil, apperr.ErrAuthExpired
		}
		if accErr != nil || acc.DeletedAt != nil {
			return nil, apperr.ErrAuthExpired
		}
		return &principal.Principal{Type: authn.SubjectPatient, ID: subID, SessionID: sid, PatientID: acc.PatientID,
			DeviceID: principal.MetaFrom(ctx).DeviceID}, nil
	}
	if claims.Type != authn.SubjectStaff {
		return nil, apperr.ErrAuthExpired
	}
	now := s.d.Now()
	s.cache.mu.Lock()
	c, ok := s.cache.m[subID]
	s.cache.mu.Unlock()
	if !ok || now.Sub(c.at) > 60*time.Second {
		st, err := s.d.Q.GetStaffByID(ctx, subID)
		if err != nil {
			return nil, apperr.ErrAuthExpired
		}
		roles, err := s.d.Q.ListStaffRoles(ctx, subID)
		if err != nil {
			return nil, err
		}
		c = cached{at: now, staff: st, roles: roles, sessionOK: map[uuid.UUID]bool{}}
	}
	s.cache.mu.Lock()
	sessionOK := c.sessionOK[sid]
	s.cache.mu.Unlock()
	if !sessionOK {
		sess, err := s.d.Q.GetActiveAuthSession(ctx, sid)
		if err != nil || sess.SubjectID != subID {
			return nil, apperr.ErrAuthExpired
		}
	}
	s.cache.mu.Lock()
	c.sessionOK[sid] = true
	s.cache.m[subID] = c
	s.cache.mu.Unlock()
	if c.staff.Status != db.RecordStatusActive {
		return nil, apperr.ErrInactive
	}
	p := &principal.Principal{Type: authn.SubjectStaff, ID: subID, SessionID: sid, MustChangePassword: c.staff.MustChangePassword,
		DeviceID: principal.MetaFrom(ctx).DeviceID}
	seen := map[uuid.UUID]bool{}
	for _, r := range c.roles {
		if !seen[r.BranchID] {
			seen[r.BranchID] = true
			p.BranchIDs = append(p.BranchIDs, r.BranchID)
		}
	}
	if len(p.BranchIDs) > 0 {
		p.BranchID = p.BranchIDs[0]
	}
	if branchHeader != "" {
		b, err := uuid.Parse(branchHeader)
		if err != nil || !seen[b] {
			return nil, apperr.Forbidden("Kamu tidak terdaftar di cabang ini.")
		}
		p.BranchID = b
	}
	var roles []principal.Role
	for _, r := range c.roles {
		if r.BranchID == p.BranchID {
			roles = append(roles, principal.Role(r.Role))
		}
	}
	p.SetRoles(roles)
	return p, nil
}

// StaffRoles: dipakai GET /me.
func (s *Service) StaffRoles(ctx context.Context, id uuid.UUID) (db.Staff, []db.ListStaffRolesRow, error) {
	st, err := s.d.Q.GetStaffByID(ctx, id)
	if err != nil {
		return st, nil, err
	}
	roles, err := s.d.Q.ListStaffRoles(ctx, id)
	return st, roles, err
}
