-- name: GetRecord :one
SELECT r.*, s.name AS created_by_name FROM session_records r JOIN staff s ON s.id = r.created_by WHERE r.session_id = $1;

-- name: GetRecordForUpdate :one
SELECT * FROM session_records WHERE session_id = $1 FOR UPDATE;

-- name: ListRecordAreas :many
SELECT area_code, side, mode FROM session_body_areas WHERE session_id = $1 ORDER BY area_code, side, mode;

-- name: UpsertRecord :one
INSERT INTO session_records (session_id, complaint, injury_id, cause, cause_note, injury_duration_value, injury_duration_unit,
  analysis, conclusion, pain_before, pain_after, treatments, treatment_note, extra_points, injury_surcharge, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
ON CONFLICT (session_id) DO UPDATE SET complaint = excluded.complaint, injury_id = excluded.injury_id, cause = excluded.cause,
  cause_note = excluded.cause_note, injury_duration_value = excluded.injury_duration_value,
  injury_duration_unit = excluded.injury_duration_unit, analysis = excluded.analysis, conclusion = excluded.conclusion,
  pain_before = excluded.pain_before, pain_after = excluded.pain_after, treatments = excluded.treatments,
  treatment_note = excluded.treatment_note, extra_points = excluded.extra_points, injury_surcharge = excluded.injury_surcharge,
  deleted_at = NULL, deleted_by = NULL
RETURNING *;

-- name: DeleteRecordAreas :exec
DELETE FROM session_body_areas WHERE session_id = $1;

-- name: InsertRecordArea :exec
INSERT INTO session_body_areas (session_id, area_code, side, mode) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: InsertRevision :one
INSERT INTO session_record_revisions (session_id, kind, version, snapshot, actor_id, device_id)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: ListRevisions :many
SELECT r.*, s.name AS actor_name FROM session_record_revisions r JOIN staff s ON s.id = r.actor_id
WHERE r.session_id = $1 ORDER BY r.at DESC, r.id DESC;

-- name: SoftDeleteRecord :exec
UPDATE session_records SET deleted_at = now(), deleted_by = $2 WHERE session_id = $1;

-- name: MarkSummarySent :exec
UPDATE session_records SET summary_sent_at = now() WHERE session_id = $1;

-- name: CreateInjury :one
INSERT INTO injuries (patient_id, title, cause, cause_note, duration_value, duration_unit)
VALUES ($1, $2, $3, $4, $5, $6) RETURNING id;

-- name: InjuryBelongsTo :one
SELECT EXISTS (SELECT 1 FROM injuries WHERE id = $1 AND patient_id = $2)::bool;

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

-- name: CountOwnerAttachments :one
SELECT count(*)::int FROM attachments WHERE owner_type = $1 AND owner_id = $2 AND status <> 'failed';
