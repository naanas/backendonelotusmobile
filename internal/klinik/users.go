package klinik

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// User Management (khusus admin) — Laravel UserController.

// GET /v1/users
func (s *Server) handleUserList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `SELECT u.id, u.name, u.username, `+userRoleSQL+` FROM users u ORDER BY u.id`)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Name, &u.Username, &u.Role); err != nil {
			serverError(w, r, err)
			return
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		serverError(w, r, err)
		return
	}
	ok(w, out)
}

// POST /v1/users — Tambah User: nama, username unik, password minimal 8. Peran selalu "user" (Laravel assignRole('user')).
func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     *string `json:"name"`
		Username *string `json:"username"`
		Password string  `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	f := map[string]string{}
	name, username := val(str(in.Name)), strings.TrimSpace(val(in.Username))
	if name == "" || len(name) > 255 {
		f["name"] = "Nama wajib diisi."
	}
	if username == "" || len(username) > 255 {
		f["username"] = "Username wajib diisi."
	}
	if len(in.Password) < 8 {
		f["password"] = "Password minimal 8 karakter."
	}
	if len(f) == 0 {
		var taken bool
		if err := s.db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1))`, username).Scan(&taken); err != nil {
			serverError(w, r, err)
			return
		}
		if taken {
			f["username"] = "Username sudah dipakai."
		}
	}
	if len(f) > 0 {
		failFields(w, f)
		return
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		serverError(w, r, err)
		return
	}
	u := User{Name: name, Username: username, Role: "user"}
	err = pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		now := nowUTC()
		if err := tx.QueryRow(r.Context(), `INSERT INTO users (name, username, password, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$4) RETURNING id`, name, username, hash, now).Scan(&u.ID); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO model_has_roles (role_id, model_type, model_id)
			SELECT id, 'App\Models\User', $1 FROM roles WHERE name = 'user' AND guard_name = 'web'`, u.ID)
		return err
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	created(w, u)
}

// DELETE /v1/users/{id} — Hapus user (token & peran ikut terhapus). Admin tidak bisa menghapus akunnya sendiri.
func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	if id == ctxUser(r.Context()).ID {
		fail(w, http.StatusConflict, "Tidak bisa menghapus akun yang sedang dipakai.")
		return
	}
	tag, err := s.db.Exec(r.Context(), `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, http.StatusNotFound, "User tidak ditemukan.")
		return
	}
	ok(w, map[string]any{"deleted": true})
}

// PUT /v1/users/{id}/password — Ubah Password (minimal 8). Sesi login lain milik user itu dicabut.
func (s *Server) handleUserPassword(w http.ResponseWriter, r *http.Request) {
	id, okID := pathID(w, r)
	if !okID {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Password) < 8 {
		failFields(w, map[string]string{"password": "Password minimal 8 karakter."})
		return
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		serverError(w, r, err)
		return
	}
	me := ctxUser(r.Context())
	err = pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `UPDATE users SET password = $2, updated_at = $3 WHERE id = $1`, id, hash, nowUTC())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		_, err = tx.Exec(r.Context(), `DELETE FROM personal_access_tokens WHERE tokenable_id = $1 AND id <> $2`, id, me.tokenID)
		return err
	})
	if err != nil {
		dbFail(w, r, err, "User tidak ditemukan.")
		return
	}
	ok(w, map[string]any{"updated": true})
}

// flexStr: menerima angka maupun teks JSON (mis. berat badan 60 atau "60").
type flexStr string

func (f *flexStr) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexStr(s)
		return nil
	}
	*f = flexStr(strings.TrimSpace(string(b)))
	return nil
}

func (f *flexStr) ptr() *string {
	if f == nil {
		return nil
	}
	s := string(*f)
	return &s
}
