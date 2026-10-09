package mobile

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

// ---------- Kelola staf (OW-08) ----------

type StaffMember struct {
	StaffUser
	Phone       *string    `json:"phone"`
	IsActive    bool       `json:"is_active"`
	LastLoginAt *time.Time `json:"last_login_at"`
}

func (s *Store) staffList(ctx context.Context, branches []string) ([]StaffMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id::text, u.username, u.name, st.roles, st.must_change_password, st.phone, st.is_active, st.last_login_at,
		       coalesce((SELECT jsonb_agg(jsonb_build_object('id', b.id, 'name', b.name, 'address', b.address) ORDER BY b.name)
		                 FROM mobile.staff_branches sb JOIN mobile.branches b ON b.id = sb.branch_id
		                 WHERE sb.user_id = st.user_id), '[]')
		FROM mobile.staff st JOIN public.users u ON u.id = st.user_id AND u.deleted_at IS NULL
		WHERE EXISTS (SELECT 1 FROM mobile.staff_branches sb WHERE sb.user_id = st.user_id AND sb.branch_id = ANY($1))
		   OR NOT EXISTS (SELECT 1 FROM mobile.staff_branches sb WHERE sb.user_id = st.user_id)
		ORDER BY st.is_active DESC, u.name
	`, branches)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (StaffMember, error) {
		var m StaffMember
		var br []byte
		if err := r.Scan(&m.ID, &m.Username, &m.Name, &m.Roles, &m.MustChangePassword, &m.Phone, &m.IsActive,
			&m.LastLoginAt, &br); err != nil {
			return m, err
		}
		m.LastLoginAt = utc(m.LastLoginAt)
		return m, json.Unmarshal(br, &m.Branches)
	})
}

func (s *Store) staffMember(ctx context.Context, id int64) (*StaffMember, error) {
	u, err := s.staffUser(ctx, id)
	if err != nil {
		return nil, err
	}
	m := StaffMember{StaffUser: *u}
	err = s.pool.QueryRow(ctx, `SELECT phone, is_active, last_login_at FROM mobile.staff WHERE user_id = $1`, id).
		Scan(&m.Phone, &m.IsActive, &m.LastLoginAt)
	m.LastLoginAt = utc(m.LastLoginAt)
	return &m, noRows(err)
}

type staffInput struct {
	Name      string   `json:"name"`
	Username  string   `json:"username"`
	Roles     []string `json:"roles"`
	BranchIDs []string `json:"branch_ids"`
	Phone     *string  `json:"phone"`
}

var usernameRe = regexp.MustCompile(`^[a-z0-9.]{4,30}$`)

func (in *staffInput) validate(creating bool) map[string][]string {
	errs := map[string][]string{}
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	if in.Name == "" {
		errs["name"] = []string{"Isi nama."}
	}
	in.Username = strings.TrimSpace(in.Username)
	if creating && !usernameRe.MatchString(in.Username) {
		errs["username"] = []string{"Username 4–30 karakter: huruf kecil, angka, atau titik."}
	}
	seen := map[string]bool{}
	roles := []string{}
	for _, r := range in.Roles {
		if r != RoleTerapis && r != RoleKasir && r != RoleOwner {
			errs["roles"] = []string{"Peran tidak dikenal."}
		} else if !seen[r] {
			seen[r] = true
			roles = append(roles, r)
		}
	}
	in.Roles = roles
	if len(roles) == 0 {
		errs["roles"] = []string{"Pilih minimal satu peran."}
	}
	if len(in.BranchIDs) == 0 {
		errs["branch_ids"] = []string{"Pilih minimal satu cabang."}
	}
	in.Phone = trimPtr(in.Phone)
	if in.Phone != nil && !validPhone(*in.Phone) {
		errs["phone"] = []string{"Nomor HP tidak valid, mis. 0812 3456 7890."}
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

func setBranches(ctx context.Context, tx pgx.Tx, userID int64, branchIDs []string) error {
	var known int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM mobile.branches WHERE id = ANY($1) AND is_active`, branchIDs).Scan(&known); err != nil {
		return err
	}
	if known != len(branchIDs) {
		return &errUser{"branch_ids", "Cabang tidak dikenal."}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mobile.staff_branches WHERE user_id = $1 AND branch_id <> ALL($2)`, userID, branchIDs); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO mobile.staff_branches (user_id, branch_id) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING
	`, userID, branchIDs)
	return err
}

// createStaff membuat akun di public.users (dipakai bersama Laravel) + peran aplikasi. Password sementara
// ditampilkan sekali; staf wajib menggantinya saat login pertama (UM-05).
func (s *Store) createStaff(ctx context.Context, in *staffInput, a actor) (int64, string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback(ctx)
	var taken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.users WHERE lower(username) = lower($1))`, in.Username).Scan(&taken); err != nil {
		return 0, "", err
	}
	if taken {
		return 0, "", &errUser{"username", "Username sudah dipakai."}
	}
	pw, err := tempPassword()
	if err != nil {
		return 0, "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return 0, "", err
	}
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO public.users (name, username, password, status, created_at, updated_at)
		VALUES ($1, $2, $3, 'aktif', now(), now()) RETURNING id
	`, in.Name, in.Username, string(hash)).Scan(&id)
	if pgConstraint(err) != "" {
		return 0, "", &errUser{"username", "Username sudah dipakai."}
	}
	if err != nil {
		return 0, "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO mobile.staff (user_id, roles, must_change_password, phone) VALUES ($1, $2, true, $3)
	`, id, in.Roles, in.Phone); err != nil {
		return 0, "", err
	}
	if err := setBranches(ctx, tx, id, in.BranchIDs); err != nil {
		return 0, "", err
	}
	if err := audit(ctx, tx, a, "staff.create", "staff", strconv.FormatInt(id, 10), map[string]any{
		"username": in.Username, "roles": in.Roles, "branch_ids": in.BranchIDs,
	}); err != nil {
		return 0, "", err
	}
	return id, pw, tx.Commit(ctx)
}

// otherActiveOwners: aturan "owner terakhir tidak bisa dinonaktifkan / dicabut perannya".
func otherActiveOwners(ctx context.Context, tx pgx.Tx, exceptID int64) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `
		SELECT count(*) FROM mobile.staff WHERE is_active AND 'owner' = ANY(roles) AND user_id <> $1
	`, exceptID).Scan(&n)
	return n, err
}

func (s *Store) updateStaff(ctx context.Context, id int64, in *staffInput, a actor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var roles []string
	if err := tx.QueryRow(ctx, `SELECT roles FROM mobile.staff WHERE user_id = $1 FOR UPDATE`, id).Scan(&roles); err != nil {
		return noRows(err)
	}
	if contains(roles, RoleOwner) && !contains(in.Roles, RoleOwner) {
		n, err := otherActiveOwners(ctx, tx, id)
		if err != nil {
			return err
		}
		if n == 0 {
			return &errUser{"roles", "Ini owner terakhir; peran owner tidak bisa dicabut."}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE public.users SET name = $2, updated_at = now() WHERE id = $1`, id, in.Name); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE mobile.staff SET roles = $2, phone = $3, updated_at = now() WHERE user_id = $1`, id, in.Roles, in.Phone); err != nil {
		return err
	}
	if err := setBranches(ctx, tx, id, in.BranchIDs); err != nil {
		return err
	}
	if err := audit(ctx, tx, a, "staff.update", "staff", strconv.FormatInt(id, 10), map[string]any{
		"before_roles": roles, "roles": in.Roles, "branch_ids": in.BranchIDs,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// setStaffActive: nonaktif mencabut semua token. Owner terakhir tidak bisa dinonaktifkan; terapis dengan
// sesi mendatang harus dipindahkan dulu (KS-08).
func (s *Store) setStaffActive(ctx context.Context, id int64, active bool, a actor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var roles []string
	if err := tx.QueryRow(ctx, `SELECT roles FROM mobile.staff WHERE user_id = $1 FOR UPDATE`, id).Scan(&roles); err != nil {
		return noRows(err)
	}
	if !active {
		if contains(roles, RoleOwner) {
			n, err := otherActiveOwners(ctx, tx, id)
			if err != nil {
				return err
			}
			if n == 0 {
				return &errUser{"is_active", "Owner terakhir tidak bisa dinonaktifkan."}
			}
		}
		var upcoming int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM mobile.sessions WHERE therapist_id = $1
			  AND status IN ('awaiting_confirmation','scheduled','arrived','running') AND end_at > now()
		`, id).Scan(&upcoming); err != nil {
			return err
		}
		if upcoming > 0 {
			return &errUser{"is_active", "Masih ada " + strconv.Itoa(upcoming) + " sesi mendatang. Pindahkan dulu ke terapis lain."}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM mobile.api_tokens WHERE user_id = $1`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE mobile.staff SET is_active = $2, updated_at = now() WHERE user_id = $1`, id, active); err != nil {
		return err
	}
	action := "staff.activate"
	if !active {
		action = "staff.deactivate"
	}
	if err := audit(ctx, tx, a, action, "staff", strconv.FormatInt(id, 10), nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) resetPasswordOf(ctx context.Context, id int64, a actor) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mobile.staff WHERE user_id = $1)`, id).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		return "", errNotFound
	}
	pw, err := resetStaffPassword(ctx, tx, id)
	if err != nil {
		return "", err
	}
	if err := audit(ctx, tx, a, "staff.reset_password", "staff", strconv.FormatInt(id, 10), nil); err != nil {
		return "", err
	}
	return pw, tx.Commit(ctx)
}

func (s *Store) revokeTokens(ctx context.Context, id int64, a actor) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM mobile.api_tokens WHERE user_id = $1`, id); err != nil {
		return err
	}
	return audit(ctx, s.pool, a, "staff.revoke_tokens", "staff", strconv.FormatInt(id, 10), nil)
}

// ---------- Cabang & ruang (OW-17 dasar) ----------

type BranchDetail struct {
	Branch
	OpeningHours openingHours `json:"opening_hours"`
	WANumber     *string      `json:"wa_number"`
	Rooms        []Room       `json:"rooms"`
}

func (s *Store) branchDetail(ctx context.Context, id string) (*BranchDetail, error) {
	var b BranchDetail
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT id, name, address, opening_hours, wa_number FROM mobile.branches WHERE id = $1`, id).
		Scan(&b.ID, &b.Name, &b.Address, &raw, &b.WANumber)
	if err != nil {
		return nil, noRows(err)
	}
	if err := json.Unmarshal(raw, &b.OpeningHours); err != nil {
		return nil, err
	}
	b.Rooms, err = s.rooms(ctx, id)
	return &b, err
}

func (s *Store) updateBranch(ctx context.Context, id string, name, address string, hours openingHours, wa *string, a actor) error {
	hj, err := json.Marshal(hours)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE mobile.branches SET name = $2, address = $3, opening_hours = $4, wa_number = $5 WHERE id = $1
	`, id, name, address, string(hj), wa)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	return audit(ctx, s.pool, a, "branch.update", "branch", id, map[string]any{"opening_hours": hours})
}

func (s *Store) saveRoom(ctx context.Context, branchID string, roomID *string, name string, capacity int, active bool, a actor) (string, error) {
	var id string
	var err error
	if roomID == nil {
		err = s.pool.QueryRow(ctx, `
			INSERT INTO mobile.rooms (branch_id, name, capacity, sort_order)
			VALUES ($1, $2, $3, (SELECT coalesce(max(sort_order), 0) + 1 FROM mobile.rooms WHERE branch_id = $1))
			RETURNING id::text
		`, branchID, name, capacity).Scan(&id)
	} else {
		err = s.pool.QueryRow(ctx, `
			UPDATE mobile.rooms SET name = $3, capacity = $4, is_active = $5 WHERE id = $1 AND branch_id = $2 RETURNING id::text
		`, *roomID, branchID, name, capacity, active).Scan(&id)
	}
	if pgConstraint(err) != "" {
		return "", &errUser{"name", "Nama ruang sudah ada di cabang ini."}
	}
	if err != nil {
		return "", noRows(err)
	}
	return id, audit(ctx, s.pool, a, "room.save", "room", id, map[string]any{"name": name, "capacity": capacity, "is_active": active})
}

// ---------- Handler ----------

func staffIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		notFound(c)
		return 0, false
	}
	return id, true
}

func branchIDs(u *StaffUser) []string {
	out := make([]string, len(u.Branches))
	for i, b := range u.Branches {
		out[i] = b.ID
	}
	return out
}

// GET /v1/staff
func (h *Handler) listStaff(c *gin.Context) {
	list, err := h.store.staffList(c.Request.Context(), branchIDs(currentUser(c)))
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, list)
}

// owner hanya boleh menempatkan staf di cabang miliknya.
func ownsBranches(u *StaffUser, ids []string) bool {
	for _, id := range ids {
		if !u.InBranch(id) {
			return false
		}
	}
	return true
}

// POST /v1/staff → { user, temporary_password }
func (h *Handler) createStaff(c *gin.Context) {
	var in staffInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	if errs := in.validate(true); errs != nil {
		badRequest(c, errs)
		return
	}
	if !ownsBranches(currentUser(c), in.BranchIDs) {
		forbidden(c)
		return
	}
	ctx := c.Request.Context()
	id, pw, err := h.store.createStaff(ctx, &in, staffActor(c))
	if err != nil {
		storeError(c, err)
		return
	}
	m, err := h.store.staffMember(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusCreated, gin.H{"user": m, "temporary_password": pw})
}

// PUT /v1/staff/{id} — nama, peran, cabang, HP (username tetap).
func (h *Handler) updateStaff(c *gin.Context) {
	id, ok := staffIDParam(c)
	if !ok {
		return
	}
	var in staffInput
	if err := c.ShouldBindJSON(&in); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	if errs := in.validate(false); errs != nil {
		badRequest(c, errs)
		return
	}
	if !ownsBranches(currentUser(c), in.BranchIDs) {
		forbidden(c)
		return
	}
	ctx := c.Request.Context()
	if err := h.store.updateStaff(ctx, id, &in, staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	m, err := h.store.staffMember(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, m)
}

// POST /v1/staff/{id}/activate · /deactivate
func (h *Handler) setStaffActive(active bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := staffIDParam(c)
		if !ok {
			return
		}
		if err := h.store.setStaffActive(c.Request.Context(), id, active, staffActor(c)); err != nil {
			storeError(c, err)
			return
		}
		noContent(c, http.StatusNoContent)
	}
}

// POST /v1/staff/{id}/reset-password → { temporary_password } (ditampilkan sekali)
func (h *Handler) resetStaffPassword(c *gin.Context) {
	id, ok := staffIDParam(c)
	if !ok {
		return
	}
	pw, err := h.store.resetPasswordOf(c.Request.Context(), id, staffActor(c))
	if err != nil {
		storeError(c, err)
		return
	}
	data(c, http.StatusOK, gin.H{"temporary_password": pw})
}

// POST /v1/staff/{id}/revoke-tokens — keluarkan dari semua perangkat.
func (h *Handler) revokeStaffTokens(c *gin.Context) {
	id, ok := staffIDParam(c)
	if !ok {
		return
	}
	if err := h.store.revokeTokens(c.Request.Context(), id, staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	noContent(c, http.StatusNoContent)
}

// GET /v1/branches/{id}
func (h *Handler) getBranch(c *gin.Context) {
	id, ok := requireBranch(c)
	if !ok {
		return
	}
	b, err := h.store.branchDetail(c.Request.Context(), id)
	if err != nil {
		storeError(c, err)
		return
	}
	data(c, http.StatusOK, b)
}

// PUT /v1/branches/{id} — owner: nama, alamat, jam operasional, nomor WA.
func (h *Handler) updateBranch(c *gin.Context) {
	id, ok := requireBranch(c)
	if !ok {
		return
	}
	var req struct {
		Name         string       `json:"name"`
		Address      string       `json:"address"`
		OpeningHours openingHours `json:"opening_hours"`
		WANumber     *string      `json:"wa_number"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		badRequest(c, map[string][]string{"body": {"Format data tidak valid."}})
		return
	}
	errs := map[string][]string{}
	if strings.TrimSpace(req.Name) == "" {
		errs["name"] = []string{"Isi nama cabang."}
	}
	if strings.TrimSpace(req.Address) == "" {
		errs["address"] = []string{"Isi alamat cabang."}
	}
	for day, hrs := range req.OpeningHours {
		n, err := strconv.Atoi(day)
		o, e1 := time.Parse("15:04", hrs[0])
		cl, e2 := time.Parse("15:04", hrs[1])
		if err != nil || n < 1 || n > 7 || e1 != nil || e2 != nil || !cl.After(o) {
			errs["opening_hours"] = []string{"Jam operasional tidak valid (format 08:00–20:00, hari 1–7)."}
		}
	}
	req.WANumber = trimPtr(req.WANumber)
	if req.WANumber != nil && !validPhone(*req.WANumber) {
		errs["wa_number"] = []string{"Nomor WA tidak valid."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	ctx := c.Request.Context()
	if err := h.store.updateBranch(ctx, id, strings.TrimSpace(req.Name), strings.TrimSpace(req.Address), req.OpeningHours, req.WANumber, staffActor(c)); err != nil {
		storeError(c, err)
		return
	}
	b, err := h.store.branchDetail(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	data(c, http.StatusOK, b)
}

// POST /v1/branches/{id}/rooms · PUT /v1/branches/{id}/rooms/{room_id}
func (h *Handler) saveRoom(c *gin.Context) {
	branchID, ok := requireBranch(c)
	if !ok {
		return
	}
	var req struct {
		Name     string `json:"name"`
		Capacity int    `json:"capacity"`
		IsActive *bool  `json:"is_active"`
	}
	_ = c.ShouldBindJSON(&req)
	req.Name = strings.TrimSpace(req.Name)
	errs := map[string][]string{}
	if req.Name == "" {
		errs["name"] = []string{"Isi nama ruang."}
	}
	if req.Capacity == 0 {
		req.Capacity = 1
	}
	if req.Capacity < 1 || req.Capacity > 20 {
		errs["capacity"] = []string{"Kapasitas 1–20."}
	}
	if len(errs) > 0 {
		badRequest(c, errs)
		return
	}
	var roomID *string
	status := http.StatusCreated
	if rid := strings.ToLower(c.Param("room_id")); rid != "" {
		if !isUUID(rid) {
			notFound(c)
			return
		}
		roomID, status = &rid, http.StatusOK
	}
	active := req.IsActive == nil || *req.IsActive
	id, err := h.store.saveRoom(c.Request.Context(), branchID, roomID, req.Name, req.Capacity, active, staffActor(c))
	if err != nil {
		storeError(c, err)
		return
	}
	data(c, status, Room{ID: id, Name: req.Name, Capacity: req.Capacity})
}
