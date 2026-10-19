-- name: ListStaff :many
SELECT * FROM staff ORDER BY status, name;

-- name: ListAllStaffRoles :many
SELECT sr.staff_id, sr.branch_id, sr.role, b.name AS branch_name
FROM staff_roles sr JOIN branches b ON b.id = sr.branch_id
ORDER BY b.created_at, sr.role;

-- name: UsernameTaken :one
SELECT EXISTS (SELECT 1 FROM staff WHERE username = sqlc.arg(username)::text AND id <> sqlc.arg(except_id)::uuid);

-- name: CreateStaff :one
INSERT INTO staff (name, username, password_hash, must_change_password, phone)
VALUES ($1, $2, $3, true, $4)
RETURNING *;

-- name: UpdateStaff :one
UPDATE staff SET name = $2, username = $3, phone = $4 WHERE id = $1 RETURNING *;

-- name: DeleteStaffRoles :exec
DELETE FROM staff_roles WHERE staff_id = $1;

-- name: InsertStaffRole :exec
INSERT INTO staff_roles (staff_id, branch_id, role) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: SetStaffStatus :one
UPDATE staff SET status = $2 WHERE id = $1 RETURNING *;

-- name: ResetStaffPassword :exec
UPDATE staff SET password_hash = $2, must_change_password = true, failed_login_count = 0, locked_until = NULL,
  password_changed_at = now()
WHERE id = $1;

-- Owner aktif lain (aturan: owner terakhir tidak boleh dinonaktifkan / dicabut perannya).
-- name: CountOtherActiveOwners :one
SELECT count(DISTINCT s.id) FROM staff s JOIN staff_roles sr ON sr.staff_id = s.id
WHERE sr.role = 'owner' AND s.status = 'active' AND s.id <> $1;

-- name: BranchExists :one
SELECT EXISTS (SELECT 1 FROM branches WHERE id = $1 AND is_active);

-- name: StaffIDsWithRole :many
SELECT DISTINCT sr.staff_id FROM staff_roles sr JOIN staff s ON s.id = sr.staff_id
WHERE sr.role = $1 AND s.status = 'active' AND (sqlc.narg(branch_id)::uuid IS NULL OR sr.branch_id = sqlc.narg(branch_id)::uuid);
