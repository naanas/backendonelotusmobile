-- name: StaffIDsWithRole :many
SELECT DISTINCT sr.staff_id FROM staff_roles sr JOIN staff s ON s.id = sr.staff_id
WHERE sr.role = $1 AND s.status = 'active' AND (sqlc.narg(branch_id)::uuid IS NULL OR sr.branch_id = sqlc.narg(branch_id)::uuid);
