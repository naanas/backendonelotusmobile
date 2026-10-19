-- name: ListApprovals :many
SELECT a.*, s.name AS requester_name
FROM approvals a LEFT JOIN staff s ON s.id = a.requested_by
WHERE (sqlc.narg(status)::approval_status IS NULL OR a.status = sqlc.narg(status)::approval_status)
  AND (sqlc.narg(type)::approval_type IS NULL OR a.type = sqlc.narg(type)::approval_type)
  AND (sqlc.narg(branch_id)::uuid IS NULL OR a.branch_id IS NULL OR a.branch_id = sqlc.narg(branch_id)::uuid)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (a.created_at, a.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg(lim);

-- name: GetApprovalForUpdate :one
SELECT * FROM approvals WHERE id = $1 FOR UPDATE;

-- name: DecideApproval :one
UPDATE approvals SET status = $2, decided_by = $3, decided_at = now(), reason = $4
WHERE id = $1 AND status = 'pending'
RETURNING *;

-- name: StaffName :one
SELECT name FROM staff WHERE id = $1;
