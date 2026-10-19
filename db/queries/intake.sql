-- name: NextQueueNumber :one
SELECT count(*)::int + 1 FROM intake_submissions
WHERE branch_id = $1 AND submitted_at >= sqlc.arg(day_start) AND submitted_at < sqlc.arg(day_end);

-- name: CreateIntake :one
INSERT INTO intake_submissions (id, branch_id, queue_number, payload, ip) VALUES ($1, $2, $3, $4, sqlc.narg(ip)::inet)
RETURNING id, branch_id, queue_number, payload, status, patient_id, processed_by, processed_at, submitted_at;

-- name: ListIntake :many
SELECT id, branch_id, queue_number, payload, status, patient_id, processed_by, processed_at, submitted_at
FROM intake_submissions
WHERE branch_id = sqlc.arg(branch_id) AND (sqlc.narg(status)::intake_status IS NULL OR status = sqlc.narg(status)::intake_status)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (submitted_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY submitted_at DESC, id DESC
LIMIT sqlc.arg(lim);

-- name: GetIntakeForUpdate :one
SELECT id, branch_id, queue_number, payload, status, patient_id, processed_by, processed_at, submitted_at
FROM intake_submissions WHERE id = $1 FOR UPDATE;

-- name: SetIntakeStatus :exec
UPDATE intake_submissions SET status = $2, patient_id = $3, processed_by = $4, processed_at = now() WHERE id = $1;

-- name: ClaimIntakeUpload :execrows
UPDATE attachments SET owner_id = $2, status = 'uploaded', uploaded_at = now()
WHERE id = $1 AND owner_type = 'intake' AND owner_id = $3 AND status = 'pending';

-- name: TodaySessionForPatient :one
SELECT id FROM sessions
WHERE patient_id = $1 AND branch_id = $2 AND status = 'scheduled'
  AND scheduled_start >= sqlc.arg(day_start) AND scheduled_start < sqlc.arg(day_end)
ORDER BY scheduled_start LIMIT 1;

-- name: MoveAttachmentsOwner :exec
UPDATE attachments SET owner_type = $3, owner_id = $4 WHERE owner_type = $1 AND owner_id = $2;
