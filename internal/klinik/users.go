package klinik

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onelotuspt/api/internal/platform/apperr"
	"github.com/onelotuspt/api/internal/platform/authn"
	"github.com/onelotuspt/api/internal/platform/principal"
)

// User Management (Laravel UserController, khusus admin): daftar, tambah (peran terapis), hapus, ubah password.

type User struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Username  string    `json:"username"`
	Role      string    `json:"role"` // admin / terapis
	CreatedAt *string   `json:"created_at"`
	Saya      bool      `json:"saya"`
	Cabang    []SesiRef `json:"cabang"` // cabang yang boleh dipilih saat login
}

const userCols = `s.id, s.name, s.username,
  CASE WHEN EXISTS (SELECT 1 FROM staff_roles r WHERE r.staff_id = s.id AND r.role IN ('admin', 'owner')) THEN 'admin' ELSE 'terapis' END,
  s.created_at,
  coalesce((SELECT json_agg(json_build_object('id', b.id, 'nama', b.name) ORDER BY b.name)
    FROM branches b WHERE b.id IN (SELECT r.branch_id FROM staff_roles r WHERE r.staff_id = s.id)), '[]'::json)`

func scanUser(row pgx.Row, me uuid.UUID) (User, error) {
	var u User
	var c time.Time
	err := row.Scan(&u.ID, &u.Name, &u.Username, &u.Role, &c, &u.Cabang)
	u.CreatedAt = fmtTime(&c)
	u.Saya = u.ID == me
	return u, err
}

// GET /v1/klinik/users
func (s *Service) userList(w http.ResponseWriter, r *http.Request) {
	me := principal.From(r.Context()).ID
	rows, err := s.d.Pool.Query(r.Context(), `SELECT `+userCols+` FROM staff s WHERE s.status = 'active' ORDER BY s.created_at, s.name`)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows, me)
		if err != nil {
			apperr.Write(w, r, err)
			return
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, out)
}

var usernameRe = regexp.MustCompile(`^[a-z0-9.]{4,30}$`)

type userInput struct {
	Name     *string `json:"name"`
	Username *string `json:"username"`
	Password *string `json:"password"`
	Role     *string `json:"role"` // opsional: "terapis" (bawaan, seperti Laravel) atau "admin"
	// Opsional: cabang yang boleh dipilih user (seperti centang cabang di Laravel). Kosong = cabang aktif admin.
	Cabang []string `json:"cabang"`
}

// cabangDipilih: id cabang dari isian; harus cabang yang dipegang admin. Kosong → nil (pemanggil memakai bawaan).
func cabangDipilih(ids []string, boleh []uuid.UUID, f map[string]string) []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, raw := range ids {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil || !slices.Contains(boleh, id) {
			f["cabang"] = "Cabang tidak dikenal atau bukan cabang yang kamu pegang."
			return nil
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func checkPassword(pw string, f map[string]string) {
	switch {
	case len(pw) < 8:
		f["password"] = "Password minimal 8 karakter."
	case len(pw) > 72:
		f["password"] = "Password maksimal 72 karakter."
	}
}

// POST /v1/klinik/users — tambah user (Laravel: name, username unik, password min 8, peran user = terapis).
func (s *Service) userCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in userInput
	if !decode(w, r, &in) {
		return
	}
	f := map[string]string{}
	name := val(clean(in.Name))
	if l := len([]rune(name)); l < 2 || l > 100 {
		f["name"] = "Nama wajib diisi (2–100 huruf)."
	}
	username := strings.ToLower(strings.TrimSpace(val(in.Username)))
	if !usernameRe.MatchString(username) {
		f["username"] = "Username 4–30 karakter: huruf kecil, angka, atau titik."
	}
	pw := val(in.Password)
	checkPassword(pw, f)
	role := "therapist"
	switch strings.ToLower(val(clean(in.Role))) {
	case "", "terapis", "user", "therapist":
	case "admin":
		role = "admin"
	default:
		f["role"] = "Pilih peran admin atau terapis."
	}
	cabang := cabangDipilih(in.Cabang, principal.From(ctx).BranchIDs, f)
	if len(f) > 0 {
		apperr.Write(w, r, apperr.Validation(f))
		return
	}
	hash, err := authn.HashPassword(pw)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	branch := principal.From(ctx).BranchID
	var id uuid.UUID
	err = pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff WHERE username = $1)`, username).Scan(&taken); err != nil {
			return err
		}
		if taken {
			return apperr.Field("username", "Username sudah dipakai.")
		}
		if err := tx.QueryRow(ctx, `INSERT INTO staff (name, username, password_hash, must_change_password, password_changed_at)
			VALUES ($1, $2, $3, false, now()) RETURNING id`, name, username, hash).Scan(&id); err != nil {
			return err
		}
		if len(cabang) > 0 {
			_, err := tx.Exec(ctx, `INSERT INTO staff_roles (staff_id, branch_id, role)
				SELECT $1, b, $3::staff_role FROM unnest($2::uuid[]) b`, id, cabang, role)
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO staff_roles (staff_id, branch_id, role)
			SELECT $1, b.id, $3::staff_role FROM branches b WHERE b.id = $2 OR ($2 = '00000000-0000-0000-0000-000000000000'::uuid AND b.is_active)`,
			id, branch, role)
		return err
	})
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	u, err := scanUser(s.d.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM staff s WHERE s.id = $1`, id), principal.From(ctx).ID)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	created(w, u)
}

// DELETE /v1/klinik/users/{id} — hapus user. User yang sudah punya riwayat (sesi, pemeriksaan, dll.) dinonaktifkan
// supaya riwayatnya tetap utuh; login & sesi aktifnya dicabut.
func (s *Service) userDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "User tidak ditemukan.")
	if !okID {
		return
	}
	if id == principal.From(ctx).ID {
		apperr.Write(w, r, apperr.Conflict("conflict", "Tidak bisa menghapus akun yang sedang dipakai."))
		return
	}
	err := pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff WHERE id = $1 AND status = 'active')`, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return pgx.ErrNoRows
		}
		if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at = now()
			WHERE subject_type = 'staff' AND subject_id = $1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		sp, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err := sp.Exec(ctx, `DELETE FROM staff WHERE id = $1`, id); err != nil {
			_ = sp.Rollback(ctx)
			var pe *pgconn.PgError
			if !errors.As(err, &pe) || pe.Code != "23503" { // bukan foreign key → error sungguhan
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE staff SET status = 'inactive' WHERE id = $1`, id)
			return err
		}
		return sp.Commit(ctx)
	})
	if err != nil {
		fail(w, r, err, "User tidak ditemukan.")
		return
	}
	ok(w, map[string]any{"deleted": true})
}

// PUT /v1/klinik/users/{id}/password — ubah password user (min 8). Login user itu di HP lain dicabut.
func (s *Service) userPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "User tidak ditemukan.")
	if !okID {
		return
	}
	var in userInput
	if !decode(w, r, &in) {
		return
	}
	f := map[string]string{}
	pw := val(in.Password)
	checkPassword(pw, f)
	if len(f) > 0 {
		apperr.Write(w, r, apperr.Validation(f))
		return
	}
	hash, err := authn.HashPassword(pw)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	me := principal.From(ctx)
	err = pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE staff SET password_hash = $2, must_change_password = false, failed_login_count = 0,
			locked_until = NULL, password_changed_at = now() WHERE id = $1 AND status = 'active'`, id, hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at = now()
			WHERE subject_type = 'staff' AND subject_id = $1 AND revoked_at IS NULL AND id <> $2`, id, me.SessionID)
		return err
	})
	if err != nil {
		fail(w, r, err, "User tidak ditemukan.")
		return
	}
	ok(w, map[string]any{"updated": true})
}

// PUT /v1/klinik/users/{id}/cabang {cabang: [id…]} — atur cabang yang boleh dipilih user saat login.
// Hanya cabang yang dipegang admin yang diubah; peran user (admin/terapis) tetap; peran owner tidak disentuh.
func (s *Service) userCabang(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, okID := uuidParam(w, r, "User tidak ditemukan.")
	if !okID {
		return
	}
	var in userInput
	if !decode(w, r, &in) {
		return
	}
	me := principal.From(ctx)
	f := map[string]string{}
	cabang := cabangDipilih(in.Cabang, me.BranchIDs, f)
	if len(f) == 0 && len(cabang) == 0 {
		f["cabang"] = "Pilih minimal satu cabang."
	}
	if len(f) > 0 {
		apperr.Write(w, r, apperr.Validation(f))
		return
	}
	err := pgx.BeginFunc(ctx, s.d.Pool, func(tx pgx.Tx) error {
		var role string
		if err := tx.QueryRow(ctx, `SELECT CASE WHEN EXISTS (SELECT 1 FROM staff_roles r WHERE r.staff_id = s.id AND r.role IN ('admin', 'owner'))
			THEN 'admin' ELSE 'therapist' END FROM staff s WHERE s.id = $1 AND s.status = 'active' FOR UPDATE`, id).Scan(&role); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM staff_roles WHERE staff_id = $1 AND role IN ('admin', 'therapist')
			AND branch_id = ANY($2::uuid[]) AND NOT branch_id = ANY($3::uuid[])`, id, me.BranchIDs, cabang); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO staff_roles (staff_id, branch_id, role)
			SELECT $1, b, $3::staff_role FROM unnest($2::uuid[]) b ON CONFLICT DO NOTHING`, id, cabang, role)
		return err
	})
	if err != nil {
		fail(w, r, err, "User tidak ditemukan.")
		return
	}
	u, err := scanUser(s.d.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM staff s WHERE s.id = $1`, id), me.ID)
	if err != nil {
		apperr.Write(w, r, err)
		return
	}
	ok(w, u)
}
