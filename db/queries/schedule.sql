-- name: InsertHomeVisit :exec
INSERT INTO home_visits (session_id, distance_km, transport_fee) VALUES ($1, $2, $3)
ON CONFLICT (session_id) DO UPDATE SET distance_km = excluded.distance_km, transport_fee = excluded.transport_fee;

-- name: GetPatientAddress :one
SELECT * FROM patient_addresses WHERE id = $1 AND patient_id = $2;

-- name: CreateBlock :one
INSERT INTO availability_blocks (id, staff_id, branch_id, starts_at, ends_at, rrule, reason)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: GetBlock :one
SELECT * FROM availability_blocks WHERE id = $1;

-- name: DeleteBlock :exec
DELETE FROM availability_blocks WHERE id = $1;

-- name: ListStaffBlocks :many
SELECT * FROM availability_blocks WHERE staff_id = $1 AND starts_at < sqlc.arg(ends_at) AND ends_at > sqlc.arg(starts_at)
ORDER BY starts_at;

-- name: ListStaffLeaves :many
SELECT * FROM leave_requests WHERE staff_id = $1 AND status IN ('pending', 'approved')
  AND starts_at < sqlc.arg(ends_at) AND ends_at > sqlc.arg(starts_at)
ORDER BY starts_at;

-- name: CountTherapistSessions :one
SELECT count(*)::int FROM sessions
WHERE therapist_id = $1 AND status IN ('pending_confirmation', 'scheduled', 'arrived')
  AND scheduled_start < sqlc.arg(ends_at) AND scheduled_end > sqlc.arg(starts_at);

-- name: CancelPendingApproval :exec
UPDATE approvals SET status = 'rejected', decided_at = now(), reason = 'Dibatalkan pengaju'
WHERE id = $1 AND status = 'pending';

-- name: GetHomeVisitForUpdate :one
SELECT * FROM home_visits WHERE session_id = $1 FOR UPDATE;

-- name: HomeVisitCheckIn :one
UPDATE home_visits SET checkin_at = $2, checkin_lat = $3, checkin_lng = $4, checkin_accuracy_m = $5,
  checkin_distance_m = $6, checkin_manual_reason = $7
WHERE session_id = $1 RETURNING *;

-- name: HomeVisitCheckOut :one
UPDATE home_visits SET checkout_at = $2 WHERE session_id = $1 RETURNING *;

-- name: HomeVisitChecklist :one
UPDATE home_visits SET checklist = $2 WHERE session_id = $1 RETURNING *;

-- name: HomeVisitCancel :one
UPDATE home_visits SET cancelled_on_site = true, cancel_reason = $2 WHERE session_id = $1 RETURNING *;
