-- name: ListOwnerAttachments :many
SELECT * FROM attachments WHERE owner_type = $1 AND owner_id = $2 AND status <> 'failed' ORDER BY created_at;

-- name: QueueMessage :exec
INSERT INTO message_outbox (channel, recipient, template_key, variables, related_type, related_id)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: CreateAttachment :one
INSERT INTO attachments (id, owner_type, owner_id, kind, storage_path, mime, size_bytes, duration_sec, uploaded_by_type, uploaded_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- name: GetAttachment :one
SELECT * FROM attachments WHERE id = $1;

-- name: MarkAttachment :one
UPDATE attachments SET status = $2, uploaded_at = CASE WHEN $2 = 'uploaded'::upload_status THEN now() END WHERE id = $1 RETURNING *;
