// Package staff: kelola akun staf oleh owner (OW-08): buat, ubah peran/cabang, nonaktifkan, reset password.
package staff

import (
	"context"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/phone"
	"github.com/onelotuspt/api/internal/platform/principal"
)

type Service struct {
	d *app.Deps
	// Forget menghapus cache principal (nonaktif/reset berlaku segera).
	Forget func(uuid.UUID)
}

func New(d *app.Deps, forget func(uuid.UUID)) *Service { return &Service{d: d, Forget: forget} }

type RoleInput struct {
	BranchID uuid.UUID
	Role     string
}

type Input struct {
	Name, Username string
	Phone          *string
	Roles          []RoleInput
}

type Member struct {
	db.Staff
	Roles []db.ListAllStaffRolesRow
}

var usernameRe = regexp.MustCompile(`^[a-z0-9.]{4,30}$`)

func (s *Service) validate(ctx context.Context, q *db.Queries, id uuid.UUID, in *Input) error {
	fields := map[string]string{}
	in.Name = strings.TrimSpace(in.Name)
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	if n := len([]rune(in.Name)); n < 2 || n > 100 {
		fields["name"] = "Nama 2–100 karakter."
	}
	if !usernameRe.MatchString(in.Username) {
		fields["username"] = "Username 4–30 karakter: huruf kecil, angka, titik."
	} else if taken, err := q.UsernameTaken(ctx, db.UsernameTakenParams{Username: in.Username, ExceptID: id}); err != nil {
		return err
	} else if taken {
		fields["username"] = "Username sudah dipakai."
	}
	if in.Phone != nil {
		p, ok := phone.Normalize(*in.Phone)
		if !ok {
			fields["phone"] = "Nomor HP belum lengkap."
		} else if p == "" {
			in.Phone = nil
		} else {
			in.Phone = &p
		}
	}
	if len(in.Roles) == 0 {
		fields["roles"] = "Pilih minimal satu peran."
	}
	for _, r := range in.Roles {
		if !db.StaffRole(r.Role).Valid() {
			fields["roles"] = "Peran tidak dikenal."
			continue
		}
		ok, err := q.BranchExists(ctx, r.BranchID)
		if err != nil {
			return err
		}
		if !ok {
			fields["roles"] = "Cabang tidak ditemukan."
		}
	}
	if len(fields) > 0 {
		return apperr.Validation(fields)
	}
	return nil
}

func (s *Service) List(ctx context.Context) ([]Member, error) {
	rows, err := s.d.Q.ListStaff(ctx)
	if err != nil {
		return nil, err
	}
	roles, err := s.d.Q.ListAllStaffRoles(ctx)
	if err != nil {
		return nil, err
	}
	by := map[uuid.UUID][]db.ListAllStaffRolesRow{}
	for _, r := range roles {
		by[r.StaffID] = append(by[r.StaffID], r)
	}
	out := make([]Member, len(rows))
	for i, st := range rows {
		out[i] = Member{Staff: st, Roles: by[st.ID]}
	}
	return out, nil
}

func (s *Service) get(ctx context.Context, q *db.Queries, id uuid.UUID) (Member, error) {
	st, err := q.GetStaffByID(ctx, id)
	if app.IsNoRows(err) {
		return Member{}, apperr.NotFound("Staf tidak ditemukan.")
	}
	if err != nil {
		return Member{}, err
	}
	roles, err := q.ListAllStaffRoles(ctx)
	if err != nil {
		return Member{}, err
	}
	m := Member{Staff: st}
	for _, r := range roles {
		if r.StaffID == id {
			m.Roles = append(m.Roles, r)
		}
	}
	return m, nil
}

func setRoles(ctx context.Context, q *db.Queries, id uuid.UUID, roles []RoleInput) error {
	if err := q.DeleteStaffRoles(ctx, id); err != nil {
		return err
	}
	for _, r := range roles {
		if err := q.InsertStaffRole(ctx, db.InsertStaffRoleParams{StaffID: id, BranchID: r.BranchID, Role: db.StaffRole(r.Role)}); err != nil {
			return err
		}
	}
	return nil
}

// Create: password sementara 10 karakter, wajib diganti saat login pertama (UM-05).
func (s *Service) Create(ctx context.Context, in Input) (Member, string, error) {
	var out Member
	pw, err := authn.TempPassword()
	if err != nil {
		return out, "", err
	}
	hash, err := authn.HashPassword(pw)
	if err != nil {
		return out, "", err
	}
	err = s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if err := s.validate(ctx, q, uuid.Nil, &in); err != nil {
			return err
		}
		st, err := q.CreateStaff(ctx, db.CreateStaffParams{Name: in.Name, Username: in.Username, PasswordHash: hash, Phone: in.Phone})
		if err != nil {
			return err
		}
		if err := setRoles(ctx, q, st.ID, in.Roles); err != nil {
			return err
		}
		if out, err = s.get(ctx, q, st.ID); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "create", ObjectType: "staff", ObjectID: st.ID.String(),
			Meta: map[string]any{"username": in.Username, "roles": in.Roles}})
	})
	return out, pw, err
}

func hasOwner(roles []RoleInput) bool {
	for _, r := range roles {
		if r.Role == string(principal.Owner) {
			return true
		}
	}
	return false
}

func (s *Service) Update(ctx context.Context, id uuid.UUID, in Input) (Member, error) {
	var out Member
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := s.get(ctx, q, id)
		if err != nil {
			return err
		}
		if err := s.validate(ctx, q, id, &in); err != nil {
			return err
		}
		wasOwner := false
		for _, r := range cur.Roles {
			wasOwner = wasOwner || r.Role == db.StaffRoleOwner
		}
		if wasOwner && !hasOwner(in.Roles) {
			n, err := q.CountOtherActiveOwners(ctx, id)
			if err != nil {
				return err
			}
			if n == 0 {
				return apperr.Field("roles", "Harus ada minimal satu owner aktif.")
			}
		}
		if _, err := q.UpdateStaff(ctx, db.UpdateStaffParams{ID: id, Name: in.Name, Username: in.Username, Phone: in.Phone}); err != nil {
			return err
		}
		if err := setRoles(ctx, q, id, in.Roles); err != nil {
			return err
		}
		if out, err = s.get(ctx, q, id); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "update", ObjectType: "staff", ObjectID: id.String(),
			Meta: map[string]any{"username": in.Username, "roles": in.Roles}})
	})
	s.Forget(id)
	return out, err
}

func (s *Service) SetActive(ctx context.Context, id uuid.UUID, active bool) (Member, error) {
	p := principal.From(ctx)
	var out Member
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		cur, err := s.get(ctx, q, id)
		if err != nil {
			return err
		}
		status := db.RecordStatusActive
		if !active {
			status = db.RecordStatusInactive
			if id == p.ID {
				return apperr.Conflict("conflict", "Tidak bisa menonaktifkan akun sendiri.")
			}
			for _, r := range cur.Roles {
				if r.Role == db.StaffRoleOwner {
					n, err := q.CountOtherActiveOwners(ctx, id)
					if err != nil {
						return err
					}
					if n == 0 {
						return apperr.Conflict("conflict", "Owner terakhir tidak bisa dinonaktifkan.")
					}
					break
				}
			}
			if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypeStaff, SubjectID: id}); err != nil {
				return err
			}
		}
		if _, err := q.SetStaffStatus(ctx, db.SetStaffStatusParams{ID: id, Status: status}); err != nil {
			return err
		}
		if out, err = s.get(ctx, q, id); err != nil {
			return err
		}
		action := "activate"
		if !active {
			action = "deactivate"
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: action, ObjectType: "staff", ObjectID: id.String()})
	})
	s.Forget(id)
	return out, err
}

// ResetPassword: password sementara baru + semua sesi dicabut. Dipakai juga saat approval password_reset disetujui.
func (s *Service) ResetPassword(ctx context.Context, q *db.Queries, id uuid.UUID) (string, error) {
	if _, err := s.get(ctx, q, id); err != nil {
		return "", err
	}
	pw, err := authn.TempPassword()
	if err != nil {
		return "", err
	}
	hash, err := authn.HashPassword(pw)
	if err != nil {
		return "", err
	}
	if err := q.ResetStaffPassword(ctx, db.ResetStaffPasswordParams{ID: id, PasswordHash: hash}); err != nil {
		return "", err
	}
	if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypeStaff, SubjectID: id}); err != nil {
		return "", err
	}
	s.Forget(id)
	return pw, app.Audit(ctx, q, app.AuditEntry{Action: "reset_password", ObjectType: "staff", ObjectID: id.String()})
}

func (s *Service) ResetPasswordTx(ctx context.Context, id uuid.UUID) (string, error) {
	var pw string
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) (err error) {
		pw, err = s.ResetPassword(ctx, q, id)
		return err
	})
	return pw, err
}

func (s *Service) SignOutAll(ctx context.Context, id uuid.UUID) error {
	err := s.d.Tx(ctx, func(q *db.Queries, _ pgx.Tx) error {
		if _, err := s.get(ctx, q, id); err != nil {
			return err
		}
		if err := q.RevokeSubjectSessions(ctx, db.RevokeSubjectSessionsParams{SubjectType: db.SubjectTypeStaff, SubjectID: id}); err != nil {
			return err
		}
		return app.Audit(ctx, q, app.AuditEntry{Action: "sign_out_all", ObjectType: "staff", ObjectID: id.String()})
	})
	s.Forget(id)
	return err
}
