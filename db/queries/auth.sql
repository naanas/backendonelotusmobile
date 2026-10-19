-- name: GetStaffByUsername :one
SELECT * FROM staff WHERE username = sqlc.arg(username)::text;

-- name: GetStaffByID :one
SELECT * FROM staff WHERE id = $1;

-- name: ListStaffRoles :many
SELECT sr.branch_id, sr.role, b.name AS branch_name, b.code AS branch_code
FROM staff_roles sr JOIN branches b ON b.id = sr.branch_id
WHERE sr.staff_id = $1 AND b.is_active
ORDER BY b.created_at, sr.role;

-- Gagal login: 5× berturut → kunci 5 menit lalu hitungan diulang (§4).
-- name: RecordLoginFailure :one
UPDATE staff SET
  failed_login_count = CASE WHEN failed_login_count + 1 >= 5 THEN 0 ELSE failed_login_count + 1 END,
  locked_until = CASE WHEN failed_login_count + 1 >= 5 THEN now() + interval '5 minutes' ELSE locked_until END
WHERE id = $1
RETURNING locked_until;

-- name: RecordLoginSuccess :exec
UPDATE staff SET failed_login_count = 0, locked_until = NULL, last_login_at = now() WHERE id = $1;

-- name: SetStaffPassword :exec
UPDATE staff SET password_hash = $2, must_change_password = $3, password_changed_at = now() WHERE id = $1;

-- Rehash bcrypt Laravel → argon2id tanpa mengubah status ganti password.
-- name: RehashStaffPassword :exec
UPDATE staff SET password_hash = $2 WHERE id = $1;

-- name: CreateAuthSession :one
INSERT INTO auth_sessions (subject_type, subject_id, refresh_token_hash, device_id, device_name, platform, app_version, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING id;

-- name: GetAuthSessionByRefresh :one
SELECT * FROM auth_sessions WHERE refresh_token_hash = $1;

-- name: GetAuthSessionByPreviousRefresh :one
SELECT * FROM auth_sessions WHERE previous_refresh_hash = sqlc.arg(hash)::text LIMIT 1;

-- Rotasi: hash lama dipindah ke previous_refresh_hash untuk deteksi pemakaian ulang.
-- name: RotateAuthSession :one
UPDATE auth_sessions SET refresh_token_hash = sqlc.arg(new_hash), previous_refresh_hash = refresh_token_hash,
  last_used_at = now(), expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id) AND refresh_token_hash = sqlc.arg(old_hash) AND revoked_at IS NULL
RETURNING id;

-- name: TouchAuthSession :exec
UPDATE auth_sessions SET last_used_at = now(), app_version = COALESCE(sqlc.narg(app_version), app_version)
WHERE id = $1 AND last_used_at < now() - interval '1 minute';

-- name: GetActiveAuthSession :one
SELECT * FROM auth_sessions WHERE id = $1 AND revoked_at IS NULL AND expires_at > now();

-- name: RevokeAuthSession :exec
UPDATE auth_sessions SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL;

-- name: RevokeSubjectSessions :exec
UPDATE auth_sessions SET revoked_at = now()
WHERE subject_type = $1 AND subject_id = $2 AND revoked_at IS NULL
  AND (sqlc.narg(except_id)::uuid IS NULL OR id <> sqlc.narg(except_id)::uuid);

-- name: SetPushToken :exec
UPDATE auth_sessions SET push_token = $2, platform = $3 WHERE id = $1;

-- name: InsertAudit :exec
INSERT INTO audit_logs (actor_type, actor_id, action, object_type, object_id, patient_id, branch_id, device_id, ip, request_id, meta)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, sqlc.narg(ip)::inet, $9, $10);

-- name: CreateApproval :one
INSERT INTO approvals (type, branch_id, subject_type, subject_id, payload, requested_by)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id;

-- name: PendingApprovalExists :one
SELECT EXISTS (SELECT 1 FROM approvals WHERE type = $1 AND subject_id = $2 AND status = 'pending');
