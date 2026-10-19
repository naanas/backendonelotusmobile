package http

import (
	"context"
	"time"

	"github.com/onelotuspt/api/internal/auth"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// GET /v1/app/config (UM-01..03): versi minimum, pemeliharaan, batas unggah.
func (s *Server) GetAppConfig(ctx context.Context, _ api.GetAppConfigRequestObject) (api.GetAppConfigResponseObject, error) {
	var out api.AppConfig
	var minVer, latest map[string]string
	if _, err := s.d.ConfigValue(ctx, "min_app_version", &minVer); err != nil {
		return nil, err
	}
	if minVer != nil {
		out.MinVersion = &struct {
			Patient *string `json:"patient,omitempty"`
			Staff   *string `json:"staff,omitempty"`
		}{Patient: optStr(minVer["patient"]), Staff: optStr(minVer["staff"])}
	}
	if ok, _ := s.d.ConfigValue(ctx, "latest_app_version", &latest); ok {
		out.LatestVersion = &struct {
			Patient *string `json:"patient,omitempty"`
			Staff   *string `json:"staff,omitempty"`
		}{Patient: optStr(latest["patient"]), Staff: optStr(latest["staff"])}
	}
	var maint struct {
		Active  bool       `json:"active"`
		Message *string    `json:"message"`
		Until   *time.Time `json:"until"`
	}
	if ok, err := s.d.ConfigValue(ctx, "maintenance", &maint); err != nil {
		return nil, err
	} else if ok {
		out.Maintenance = &struct {
			Active  *bool      `json:"active,omitempty"`
			Message *string    `json:"message"`
			Until   *time.Time `json:"until"`
		}{Active: &maint.Active, Message: maint.Message, Until: maint.Until}
	}
	var policy string
	if ok, _ := s.d.ConfigValue(ctx, "policy_version", &policy); ok {
		out.PolicyVersion = &policy
	}
	qris := 15
	_, _ = s.d.ConfigValue(ctx, "qris_expiry_min", &qris)
	out.Limits = &struct {
		AttachmentMaxMb       *int `json:"attachment_max_mb,omitempty"`
		AttachmentsPerSession *int `json:"attachments_per_session,omitempty"`
		QrisExpiryMin         *int `json:"qris_expiry_min,omitempty"`
		VoiceMaxSec           *int `json:"voice_max_sec,omitempty"`
	}{AttachmentMaxMb: ptr(10), AttachmentsPerSession: ptr(10), QrisExpiryMin: &qris, VoiceMaxSec: ptr(120)}
	out.ServerTime = ptr(s.d.Now().UTC())
	return api.GetAppConfig200JSONResponse{Data: out}, nil
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func tokenPair(t *auth.Tokens) api.TokenPair {
	return api.TokenPair{AccessToken: t.Access, AccessExpiresAt: ptr(t.AccessExpiresAt.UTC()),
		RefreshToken: t.Refresh, RefreshExpiresAt: ptr(t.RefreshExpiresAt.UTC()), MustChangePassword: ptr(t.MustChangePassword)}
}

func (s *Server) PostAuthStaffLogin(ctx context.Context, req api.PostAuthStaffLoginRequestObject) (api.PostAuthStaffLoginResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	b := req.Body
	t, err := s.svc.Auth.LoginStaff(ctx, auth.LoginInput{Username: b.Username, Password: b.Password, DeviceID: b.DeviceId,
		DeviceName: deref(b.DeviceName), Platform: string(b.Platform), AppVersion: deref(b.AppVersion)})
	if err != nil {
		return nil, err
	}
	return api.PostAuthStaffLogin200JSONResponse{Data: tokenPair(t)}, nil
}

func (s *Server) PostAuthRefresh(ctx context.Context, req api.PostAuthRefreshRequestObject) (api.PostAuthRefreshResponseObject, error) {
	if req.Body == nil || req.Body.RefreshToken == "" {
		return nil, apperr.Field("refresh_token", "refresh_token wajib diisi.")
	}
	t, err := s.svc.Auth.Refresh(ctx, req.Body.RefreshToken)
	if err != nil {
		return nil, err
	}
	return api.PostAuthRefresh200JSONResponse{Data: tokenPair(t)}, nil
}

func (s *Server) PostAuthLogout(ctx context.Context, _ api.PostAuthLogoutRequestObject) (api.PostAuthLogoutResponseObject, error) {
	if err := s.svc.Auth.Logout(ctx); err != nil {
		return nil, err
	}
	return api.PostAuthLogout204Response{}, nil
}

func (s *Server) PostAuthStaffFirstLogin(ctx context.Context, req api.PostAuthStaffFirstLoginRequestObject) (api.PostAuthStaffFirstLoginResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	t, err := s.svc.Auth.FirstLogin(ctx, req.Body.NewPassword)
	if err != nil {
		return nil, err
	}
	return api.PostAuthStaffFirstLogin200JSONResponse{Data: tokenPair(t)}, nil
}

func (s *Server) PostAuthStaffPassword(ctx context.Context, req api.PostAuthStaffPasswordRequestObject) (api.PostAuthStaffPasswordResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	if err := s.svc.Auth.ChangePassword(ctx, req.Body.OldPassword, req.Body.NewPassword); err != nil {
		return nil, err
	}
	return api.PostAuthStaffPassword204Response{}, nil
}

func (s *Server) PostAuthStaffForgot(ctx context.Context, req api.PostAuthStaffForgotRequestObject) (api.PostAuthStaffForgotResponseObject, error) {
	if req.Body == nil || req.Body.Username == "" {
		return nil, apperr.Field("username", "Isi username.")
	}
	if err := s.svc.Auth.Forgot(ctx, req.Body.Username, deref(req.Body.Note)); err != nil {
		return nil, err
	}
	return api.PostAuthStaffForgot202Response{}, nil
}

// GET /v1/me: profil staf, semua peran per cabang, izin efektif cabang aktif.
func (s *Server) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	p, err := asStaff(ctx)
	if err != nil {
		return nil, err
	}
	st, roles, err := s.svc.Auth.StaffRoles(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	out := api.Me{Id: st.ID, Name: st.Name, Username: ptr(st.Username), MustChangePassword: ptr(st.MustChangePassword),
		Roles: []api.RoleAssignment{}, Permissions: ptr(principal.Permissions(p.Roles))}
	for _, r := range roles {
		out.Roles = append(out.Roles, api.RoleAssignment{BranchId: r.BranchID, BranchName: ptr(r.BranchName), Role: api.RoleAssignmentRole(r.Role)})
	}
	return api.GetMe200JSONResponse{Data: out}, nil
}

func (s *Server) PostMeDevices(ctx context.Context, req api.PostMeDevicesRequestObject) (api.PostMeDevicesResponseObject, error) {
	p := principal.From(ctx)
	if req.Body == nil || req.Body.PushToken == "" {
		return nil, apperr.Field("push_token", "push_token wajib diisi.")
	}
	platform := string(req.Body.Platform)
	if err := s.d.Q.SetPushToken(ctx, db.SetPushTokenParams{ID: p.SessionID, PushToken: &req.Body.PushToken, Platform: &platform}); err != nil {
		return nil, err
	}
	return api.PostMeDevices204Response{}, nil
}
