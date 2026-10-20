package http

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onelotuspt/api/internal/approvals"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/notify"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
	"github.com/onelotuspt/api/internal/staff"
)

func pageInfo(i page.Info) api.PageInfo {
	return api.PageInfo{NextCursor: i.NextCursor, HasMore: i.HasMore}
}

func jsonMap(raw []byte) *map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return &m
}

// ---- Staf (OW-08) ----

func staffOut(m staff.Member) api.Staff {
	roles := []api.RoleAssignment{}
	for _, r := range m.Roles {
		roles = append(roles, api.RoleAssignment{BranchId: r.BranchID, BranchName: ptr(r.BranchName), Role: api.RoleAssignmentRole(r.Role)})
	}
	return api.Staff{Id: m.ID, Name: m.Name, Username: m.Username, Phone: m.Phone, Status: api.StaffStatus(m.Status),
		LastLoginAt: m.LastLoginAt, Roles: &roles}
}

func staffInput(b *api.StaffInput) (staff.Input, error) {
	if b == nil {
		return staff.Input{}, apperr.ErrBadRequest
	}
	in := staff.Input{Name: b.Name, Username: b.Username, Phone: b.Phone}
	for _, r := range b.Roles {
		in.Roles = append(in.Roles, staff.RoleInput{BranchID: r.BranchId, Role: string(r.Role)})
	}
	return in, nil
}

// GET /v1/staff: owner → semua staf. Penyimpangan dari spec (tidak ada daftar terapis untuk kasir di §API):
// peran dengan sessions.read_all (kasir) mendapat terapis aktif cabang aktif saja, tanpa HP, untuk memilih
// terapis saat membuat/memindah jadwal (KS-06/KS-08).
func (s *Server) GetStaff(ctx context.Context, _ api.GetStaffRequestObject) (api.GetStaffResponseObject, error) {
	p, err := asStaff(ctx)
	if err != nil {
		return nil, err
	}
	// Terapis: daftar kasir cabang untuk serah terima kas (TR-11).
	cashiersOnly := !p.Can(principal.StaffManage) && !p.Can(principal.SessionsReadAll)
	if cashiersOnly && !p.HasRole(principal.Therapist) {
		return nil, apperr.Forbidden("")
	}
	list, err := s.svc.Staff.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Staff, 0, len(list))
	for _, m := range list {
		if !p.Can(principal.StaffManage) {
			want := db.StaffRoleTherapist
			if cashiersOnly {
				want = db.StaffRoleCashier
			}
			if m.Status != db.RecordStatusActive || !hasRoleIn(m, p.BranchID, want) {
				continue
			}
			m.Phone, m.LastLoginAt = nil, nil
		}
		out = append(out, staffOut(m))
	}
	return api.GetStaff200JSONResponse{Data: out, Page: api.PageInfo{}}, nil
}

func (s *Server) PostStaff(ctx context.Context, req api.PostStaffRequestObject) (api.PostStaffResponseObject, error) {
	if _, err := can(ctx, principal.StaffManage); err != nil {
		return nil, err
	}
	in, err := staffInput(req.Body)
	if err != nil {
		return nil, err
	}
	m, pw, err := s.svc.Staff.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	return api.PostStaff201JSONResponse{Data: api.StaffCreated{Staff: staffOut(m), TemporaryPassword: pw}}, nil
}

func (s *Server) PatchStaffId(ctx context.Context, req api.PatchStaffIdRequestObject) (api.PatchStaffIdResponseObject, error) {
	if _, err := can(ctx, principal.StaffManage); err != nil {
		return nil, err
	}
	in, err := staffInput(req.Body)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Staff.Update(ctx, req.Id, in)
	if err != nil {
		return nil, err
	}
	return api.PatchStaffId200JSONResponse{Data: staffOut(m)}, nil
}

func (s *Server) PostStaffIdDeactivate(ctx context.Context, req api.PostStaffIdDeactivateRequestObject) (api.PostStaffIdDeactivateResponseObject, error) {
	if _, err := can(ctx, principal.StaffManage); err != nil {
		return nil, err
	}
	m, err := s.svc.Staff.SetActive(ctx, req.Id, false)
	if err != nil {
		return nil, err
	}
	return api.PostStaffIdDeactivate200JSONResponse{Data: staffOut(m)}, nil
}

func (s *Server) PostStaffIdActivate(ctx context.Context, req api.PostStaffIdActivateRequestObject) (api.PostStaffIdActivateResponseObject, error) {
	if _, err := can(ctx, principal.StaffManage); err != nil {
		return nil, err
	}
	m, err := s.svc.Staff.SetActive(ctx, req.Id, true)
	if err != nil {
		return nil, err
	}
	return api.PostStaffIdActivate200JSONResponse{Data: staffOut(m)}, nil
}

func (s *Server) PostStaffIdResetPassword(ctx context.Context, req api.PostStaffIdResetPasswordRequestObject) (api.PostStaffIdResetPasswordResponseObject, error) {
	if _, err := can(ctx, principal.StaffManage); err != nil {
		return nil, err
	}
	pw, err := s.svc.Staff.ResetPasswordTx(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	var out api.PostStaffIdResetPassword200JSONResponse
	out.Data.TemporaryPassword = pw
	return out, nil
}

func (s *Server) PostStaffIdSignOutAll(ctx context.Context, req api.PostStaffIdSignOutAllRequestObject) (api.PostStaffIdSignOutAllResponseObject, error) {
	if _, err := can(ctx, principal.StaffManage); err != nil {
		return nil, err
	}
	if err := s.svc.Staff.SignOutAll(ctx, req.Id); err != nil {
		return nil, err
	}
	return api.PostStaffIdSignOutAll204Response{}, nil
}

// ---- Persetujuan (OW-06) ----

func approvalOut(a db.Approval, requester *string) api.Approval {
	out := api.Approval{Id: a.ID, Type: api.ApprovalType(a.Type), Status: api.ApprovalStatus(a.Status),
		SubjectType: ptr(a.SubjectType), SubjectId: ptr(a.SubjectID), Payload: jsonMap(a.Payload),
		CreatedAt: ptr(a.CreatedAt), DecidedAt: a.DecidedAt, Reason: a.Reason}
	if a.RequestedBy != nil {
		out.RequestedBy = &struct {
			Id   *uuid.UUID `json:"id,omitempty"`
			Name *string    `json:"name,omitempty"`
		}{Id: a.RequestedBy, Name: requester}
	}
	return out
}

func (s *Server) GetApprovals(ctx context.Context, req api.GetApprovalsRequestObject) (api.GetApprovalsResponseObject, error) {
	if _, err := can(ctx, principal.ApprovalsDecide); err != nil {
		return nil, err
	}
	rows, info, err := s.svc.Approvals.List(ctx, approvals.ListInput{Status: req.Params.Status, Type: req.Params.Type})
	if err != nil {
		return nil, err
	}
	out := make([]api.Approval, len(rows))
	for i, r := range rows {
		out[i] = approvalOut(db.Approval{ID: r.ID, Type: r.Type, BranchID: r.BranchID, SubjectType: r.SubjectType,
			SubjectID: r.SubjectID, Payload: r.Payload, RequestedBy: r.RequestedBy, Status: r.Status, DecidedBy: r.DecidedBy,
			DecidedAt: r.DecidedAt, Reason: r.Reason, CreatedAt: r.CreatedAt}, r.RequesterName)
	}
	return api.GetApprovals200JSONResponse{Data: out, Page: pageInfo(info)}, nil
}

func (s *Server) PostApprovalsIdDecide(ctx context.Context, req api.PostApprovalsIdDecideRequestObject) (api.PostApprovalsIdDecideResponseObject, error) {
	if _, err := can(ctx, principal.ApprovalsDecide); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	res, err := s.svc.Approvals.Decide(ctx, req.Id, req.Body.Decision == "approve", deref(req.Body.Reason))
	if err != nil {
		return nil, err
	}
	return api.PostApprovalsIdDecide200JSONResponse{Data: api.ApprovalResult{Approval: approvalOut(res.Approval, res.RequesterName),
		TemporaryPassword: res.TemporaryPassword}}, nil
}

// ---- Notifikasi (UM-09, UM-13) ----

func subject(ctx context.Context) (db.SubjectType, uuid.UUID) {
	p := principal.From(ctx)
	return db.SubjectType(p.Type), p.ID
}

func (s *Server) GetNotifications(ctx context.Context, req api.GetNotificationsRequestObject) (api.GetNotificationsResponseObject, error) {
	kind, id := subject(ctx)
	c, err := page.Decode(req.Params.Cursor)
	if err != nil {
		return nil, err
	}
	limit := page.Limit(req.Params.Limit)
	rows, err := s.d.Q.ListNotifications(ctx, db.ListNotificationsParams{RecipientType: kind, RecipientID: id,
		UnreadOnly: deref(req.Params.UnreadOnly), BeforeAt: c.At, BeforeID: c.ID, Lim: int32(limit + 1)})
	if err != nil {
		return nil, err
	}
	rows, info := page.Trim(rows, limit, func(n db.Notification) (time.Time, uuid.UUID) { return n.CreatedAt, n.ID })
	out := make([]api.Notification, len(rows))
	for i, n := range rows {
		out[i] = api.Notification{Id: n.ID, Type: n.Type, Title: n.Title, Body: ptr(n.Body), DeepLink: n.DeepLink,
			Data: jsonMap(n.Data), ReadAt: n.ReadAt, CreatedAt: n.CreatedAt}
	}
	return api.GetNotifications200JSONResponse{Data: out, Page: pageInfo(info)}, nil
}

func (s *Server) PostNotificationsIdRead(ctx context.Context, req api.PostNotificationsIdReadRequestObject) (api.PostNotificationsIdReadResponseObject, error) {
	kind, id := subject(ctx)
	n, err := s.d.Q.MarkNotificationRead(ctx, db.MarkNotificationReadParams{ID: req.Id, RecipientType: kind, RecipientID: id})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, apperr.NotFound("Notifikasi tidak ditemukan.")
	}
	return api.PostNotificationsIdRead204Response{}, nil
}

func (s *Server) PostNotificationsReadAll(ctx context.Context, _ api.PostNotificationsReadAllRequestObject) (api.PostNotificationsReadAllResponseObject, error) {
	kind, id := subject(ctx)
	if err := s.d.Q.MarkAllNotificationsRead(ctx, db.MarkAllNotificationsReadParams{RecipientType: kind, RecipientID: id}); err != nil {
		return nil, err
	}
	return api.PostNotificationsReadAll204Response{}, nil
}

func (s *Server) DeleteNotificationsId(ctx context.Context, req api.DeleteNotificationsIdRequestObject) (api.DeleteNotificationsIdResponseObject, error) {
	kind, id := subject(ctx)
	n, err := s.d.Q.DeleteNotification(ctx, db.DeleteNotificationParams{ID: req.Id, RecipientType: kind, RecipientID: id})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, apperr.NotFound("Notifikasi tidak ditemukan.")
	}
	return api.DeleteNotificationsId204Response{}, nil
}

func (s *Server) settingsOut(ctx context.Context) (api.NotificationSettings, error) {
	kind, id := subject(ctx)
	st, err := s.svc.Notify.Settings(ctx, kind, id)
	if err != nil {
		return api.NotificationSettings{}, err
	}
	type typ = struct {
		Enabled *bool   `json:"enabled,omitempty"`
		Label   *string `json:"label,omitempty"`
		Locked  *bool   `json:"locked,omitempty"`
		Type    *string `json:"type,omitempty"`
	}
	types := []typ{}
	for _, t := range notify.StaffTypes {
		enabled, ok := st.Types[t.Key]
		if !ok || t.Locked {
			enabled = true
		}
		types = append(types, typ{Type: ptr(t.Key), Label: ptr(t.Label), Locked: ptr(t.Locked), Enabled: ptr(enabled)})
	}
	return api.NotificationSettings{Types: &types, QuietHours: &struct {
		Enabled *bool   `json:"enabled,omitempty"`
		End     *string `json:"end,omitempty"`
		Start   *string `json:"start,omitempty"`
	}{Enabled: ptr(st.QuietEnabled), Start: ptr(st.QuietStart), End: ptr(st.QuietEnd)}}, nil
}

func (s *Server) GetMeNotificationSettings(ctx context.Context, _ api.GetMeNotificationSettingsRequestObject) (api.GetMeNotificationSettingsResponseObject, error) {
	out, err := s.settingsOut(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetMeNotificationSettings200JSONResponse{Data: out}, nil
}

func parseClock(s string) (pgtype.Time, bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return pgtype.Time{}, false
	}
	h, m := int64(parts[0][0]-'0')*10+int64(parts[0][1]-'0'), int64(parts[1][0]-'0')*10+int64(parts[1][1]-'0')
	if h > 23 || m > 59 {
		return pgtype.Time{}, false
	}
	return pgtype.Time{Microseconds: (h*60 + m) * 60_000_000, Valid: true}, true
}

func (s *Server) PutMeNotificationSettings(ctx context.Context, req api.PutMeNotificationSettingsRequestObject) (api.PutMeNotificationSettingsResponseObject, error) {
	if req.Body == nil {
		return nil, apperr.ErrBadRequest
	}
	kind, id := subject(ctx)
	if req.Body.Types != nil {
		for _, t := range *req.Body.Types {
			key := deref(t.Type)
			if !notify.KnownType(key) || notify.TypeLocked(key) || t.Enabled == nil {
				continue // jenis terkunci diabaikan
			}
			if err := s.d.Q.UpsertNotificationPref(ctx, db.UpsertNotificationPrefParams{SubjectType: kind, SubjectID: id, Type: key, Enabled: *t.Enabled}); err != nil {
				return nil, err
			}
		}
	}
	if qh := req.Body.QuietHours; qh != nil {
		start, ok1 := parseClock(deref(qh.Start))
		end, ok2 := parseClock(deref(qh.End))
		if !ok1 || !ok2 {
			return nil, apperr.Field("quiet_hours", "Format jam HH:MM.")
		}
		if err := s.d.Q.UpsertQuietHours(ctx, db.UpsertQuietHoursParams{SubjectType: kind, SubjectID: id, Starts: start, Ends: end, Enabled: deref(qh.Enabled)}); err != nil {
			return nil, err
		}
	}
	out, err := s.settingsOut(ctx)
	if err != nil {
		return nil, err
	}
	return api.PutMeNotificationSettings200JSONResponse{Data: out}, nil
}

func hasRoleIn(m staff.Member, branch uuid.UUID, role db.StaffRole) bool {
	for _, r := range m.Roles {
		if r.BranchID == branch && r.Role == role {
			return true
		}
	}
	return false
}
