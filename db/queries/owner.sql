-- ---- Audit log (OW-18) ----
-- name: ClaimOutbox :many
UPDATE message_outbox SET status = 'sending', attempts = attempts + 1
WHERE id IN (SELECT id FROM message_outbox WHERE status IN ('queued', 'failed') AND send_after <= now() AND attempts < 5
               AND channel::text = ANY (sqlc.arg(channels)::text[])
             ORDER BY send_after LIMIT 20 FOR UPDATE SKIP LOCKED)
RETURNING *;

-- name: OutboxSent :exec
UPDATE message_outbox SET status = 'sent', sent_at = now(), provider_ref = $2, last_error = NULL WHERE id = $1;

-- name: OutboxFailed :exec
UPDATE message_outbox SET status = CASE WHEN attempts >= 5 THEN 'cancelled'::outbox_status ELSE 'failed'::outbox_status END,
  last_error = $2, send_after = now() + sqlc.arg(retry_in)::interval WHERE id = $1;

-- name: OutboxByProviderRef :exec
UPDATE message_outbox SET status = $2, last_error = $3 WHERE provider_ref = $1;

-- name: PushTokensOf :many
SELECT push_token FROM auth_sessions WHERE subject_type = $1 AND subject_id = $2 AND revoked_at IS NULL AND push_token IS NOT NULL;

-- name: CleanupNotifications :exec
DELETE FROM notifications WHERE created_at < now() - make_interval(days => sqlc.arg(days)::int);

-- name: ExpirePackages :exec
UPDATE package_ownerships SET status = 'expired' WHERE status = 'active' AND expires_on < (now() AT TIME ZONE 'Asia/Jakarta')::date;

-- name: QueuePush :exec
INSERT INTO message_outbox (channel, recipient, template_key, variables, body, related_type, related_id, send_after)
VALUES ('push', $1, $2, $3, $4, $5, $6, $7);

-- name: PrefEnabled :one
SELECT coalesce((SELECT enabled FROM notification_prefs WHERE subject_type = $1 AND subject_id = $2 AND type = $3), true)::bool;

-- name: GetQuietHoursOf :one
SELECT * FROM quiet_hours WHERE subject_type = $1 AND subject_id = $2;

-- Pengingat H-1 (10.00 WIB): sesi besok yang belum diingatkan.
-- name: SessionsForReminder :many
SELECT se.id, se.scheduled_start, p.name, p.phone, b.name AS branch_name, coalesce(st.name, '')::text AS therapist_name
FROM sessions se JOIN patients p ON p.id = se.patient_id JOIN branches b ON b.id = se.branch_id
LEFT JOIN staff st ON st.id = se.therapist_id
WHERE se.status IN ('scheduled', 'pending_confirmation') AND p.phone IS NOT NULL
  AND (se.scheduled_start AT TIME ZONE 'Asia/Jakarta')::date = sqlc.arg(day)::date
  AND coalesce((SELECT c.reminders FROM consents c WHERE c.patient_id = p.id ORDER BY c.accepted_at DESC LIMIT 1), false)
  AND NOT EXISTS (SELECT 1 FROM message_outbox o WHERE o.related_type = 'session' AND o.related_id = se.id AND o.template_key = sqlc.arg(template_key)::text);

-- name: SessionsForFollowup :many
SELECT se.id, se.scheduled_start, p.name, p.phone, b.name AS branch_name, coalesce(st.name, '')::text AS therapist_name
FROM sessions se JOIN patients p ON p.id = se.patient_id JOIN branches b ON b.id = se.branch_id
LEFT JOIN staff st ON st.id = se.therapist_id
WHERE se.status = 'completed' AND p.phone IS NOT NULL
  AND (se.scheduled_start AT TIME ZONE 'Asia/Jakarta')::date = sqlc.arg(day)::date
  AND coalesce((SELECT c.reminders FROM consents c WHERE c.patient_id = p.id ORDER BY c.accepted_at DESC LIMIT 1), false)
  AND NOT EXISTS (SELECT 1 FROM message_outbox o WHERE o.related_type = 'session' AND o.related_id = se.id AND o.template_key = sqlc.arg(template_key)::text);

-- name: TemplateByKey :one
SELECT * FROM templates WHERE kind = 'wa_message' AND key = $1 AND is_active ORDER BY service_id NULLS FIRST LIMIT 1;
