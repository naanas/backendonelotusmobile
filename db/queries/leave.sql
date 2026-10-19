-- name: CreateLeave :one
INSERT INTO leave_requests (staff_id, starts_at, ends_at, all_day, reason_code, note)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: SetLeaveApproval :exec
UPDATE leave_requests SET approval_id = $2 WHERE id = $1;

-- name: GetLeave :one
SELECT * FROM leave_requests WHERE id = $1;

-- name: SetLeaveStatus :one
UPDATE leave_requests SET status = $2 WHERE id = $1 RETURNING *;

-- Cuti disetujui → sesi terapis di rentang itu perlu dipindah (KS-08).
-- name: MarkSessionsNeedsAction :many
UPDATE sessions SET needs_action = true
WHERE therapist_id = $1 AND scheduled_start < sqlc.arg(ends_at) AND scheduled_end > sqlc.arg(starts_at)
  AND status IN ('pending_confirmation', 'scheduled')
RETURNING id, branch_id;

-- name: ListOwnLeaves :many
SELECT * FROM leave_requests WHERE staff_id = $1 ORDER BY starts_at DESC LIMIT 50;
