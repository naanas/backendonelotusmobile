-- ---- Audit log (OW-18) ----
-- name: ListAuditLogs :many
SELECT a.id, a.at, a.actor_type, a.actor_id, a.action, a.object_type, a.object_id, a.patient_id, a.branch_id, a.device_id,
  a.request_id, a.meta, coalesce(s.name, '')::text AS actor_name
FROM audit_logs a LEFT JOIN staff s ON s.id = a.actor_id
WHERE (sqlc.narg(actor_id)::uuid IS NULL OR a.actor_id = sqlc.narg(actor_id)::uuid)
  AND (sqlc.narg(action)::text IS NULL OR a.action = sqlc.narg(action)::text)
  AND (sqlc.narg(patient_id)::uuid IS NULL OR a.patient_id = sqlc.narg(patient_id)::uuid)
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR a.at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR a.at < sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(before_id)::bigint IS NULL OR a.id < sqlc.narg(before_id)::bigint)
  AND (a.branch_id IS NULL OR a.branch_id = ANY (sqlc.arg(branch_ids)::uuid[]))
ORDER BY a.id DESC
LIMIT sqlc.arg(lim);

-- ---- Rekonsiliasi gateway (OW-19) ----
-- name: ListSettlements :many
SELECT * FROM gateway_settlements
WHERE (sqlc.narg(settlement_date)::date IS NULL OR settlement_date = sqlc.narg(settlement_date)::date)
  AND (sqlc.narg(status)::text IS NULL OR match_status::text = sqlc.narg(status)::text)
ORDER BY settlement_date DESC, imported_at DESC LIMIT 500;

-- name: CheckSettlement :one
UPDATE gateway_settlements SET match_status = 'checked', checked_by = $2, checked_note = $3 WHERE id = $1 RETURNING *;

-- name: UpsertSettlement :exec
INSERT INTO gateway_settlements (gateway, settlement_date, gateway_ref, payment_id, gross, mdr, net, match_status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (gateway, gateway_ref) DO UPDATE SET payment_id = excluded.payment_id, gross = excluded.gross, mdr = excluded.mdr,
  net = excluded.net, match_status = CASE WHEN gateway_settlements.match_status = 'checked' THEN 'checked'::settle_status ELSE excluded.match_status END;

-- name: PaymentByRef :one
SELECT id, amount, status FROM payments WHERE gateway = 'tripay' AND gateway_ref = $1;

-- ---- Kampanye pengingat (OW-20) ----
-- name: SegmentInactive :many
SELECT p.id, p.number, p.name, p.birth_date, p.gender, p.phone, p.is_archived,
  coalesce((SELECT c.reminders FROM consents c WHERE c.patient_id = p.id ORDER BY c.accepted_at DESC LIMIT 1), false)::bool AS reminders_ok
FROM patients p
WHERE p.merged_into_id IS NULL AND NOT p.is_archived AND p.phone IS NOT NULL
  AND greatest(
    (SELECT max(s.scheduled_start) FROM sessions s WHERE s.patient_id = p.id AND s.status = 'completed'),
    (SELECT max(lr.record_date)::timestamptz FROM legacy_records lr WHERE lr.patient_id = p.id)) < now() - make_interval(days => sqlc.arg(days)::int)
  AND (sqlc.narg(branch_id)::uuid IS NULL OR p.home_branch_id = sqlc.narg(branch_id)::uuid)
ORDER BY p.number LIMIT 2000;

-- name: SegmentPackageLow :many
SELECT DISTINCT p.id, p.number, p.name, p.birth_date, p.gender, p.phone, p.is_archived,
  coalesce((SELECT c.reminders FROM consents c WHERE c.patient_id = p.id ORDER BY c.accepted_at DESC LIMIT 1), false)::bool AS reminders_ok
FROM patients p JOIN package_ownerships po ON po.patient_id = p.id
WHERE po.status = 'active' AND po.sessions_total - po.sessions_used <= sqlc.arg(remaining)::int AND p.phone IS NOT NULL
  AND p.merged_into_id IS NULL AND (sqlc.narg(branch_id)::uuid IS NULL OR po.branch_id = sqlc.narg(branch_id)::uuid)
ORDER BY p.number LIMIT 2000;

-- name: SegmentReceivables :many
SELECT DISTINCT p.id, p.number, p.name, p.birth_date, p.gender, p.phone, p.is_archived,
  coalesce((SELECT c.reminders FROM consents c WHERE c.patient_id = p.id ORDER BY c.accepted_at DESC LIMIT 1), false)::bool AS reminders_ok
FROM patients p JOIN invoices i ON i.patient_id = p.id
WHERE i.status IN ('unpaid', 'awaiting_payment', 'partially_paid') AND i.balance > 0 AND p.phone IS NOT NULL
  AND (sqlc.narg(branch_id)::uuid IS NULL OR i.branch_id = sqlc.narg(branch_id)::uuid)
ORDER BY p.number LIMIT 2000;

-- name: GetTemplate :one
SELECT * FROM templates WHERE id = $1;

-- name: CreateCampaign :one
INSERT INTO campaigns (segment, template_id, excluded_ids, recipient_count, created_by, sent_at)
VALUES ($1, $2, $3, $4, $5, now()) RETURNING id;

-- name: QueueCampaignMessage :exec
INSERT INTO message_outbox (channel, recipient, template_key, variables, body, related_type, related_id, campaign_id)
VALUES ('whatsapp', $1, $2, $3, $4, 'patient', $5, $6);

-- ---- Ekspor ----
-- name: CreateExport :one
INSERT INTO exports (requested_by, report, params, format, include_contacts, reason) VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: GetExport :one
SELECT * FROM exports WHERE id = $1;

-- name: SetExportStatus :exec
UPDATE exports SET status = $2, file_path = $3, finished_at = CASE WHEN $2 IN ('ready', 'failed') THEN now() END WHERE id = $1;

-- ---- Outbox (worker) ----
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

-- name: OutboxRequeue :exec
UPDATE message_outbox SET status = 'queued', attempts = greatest(attempts - 1, 0), send_after = now() + interval '10 minutes' WHERE id = $1;

-- name: OutboxByProviderRef :exec
UPDATE message_outbox SET status = $2, last_error = $3 WHERE provider_ref = $1;

-- name: PushTokensOf :many
SELECT push_token FROM auth_sessions WHERE subject_type = $1 AND subject_id = $2 AND revoked_at IS NULL AND push_token IS NOT NULL;

-- name: CleanupNotifications :exec
DELETE FROM notifications WHERE created_at < now() - make_interval(days => sqlc.arg(days)::int);

-- name: ExpirePackages :exec
UPDATE package_ownerships SET status = 'expired' WHERE status = 'active' AND expires_on < (now() AT TIME ZONE 'Asia/Jakarta')::date;

-- name: ExpirePoints :exec
INSERT INTO points_ledger (patient_id, delta, reason, note)
SELECT l.patient_id, -sum(l.delta)::int, 'expire', 'poin kedaluwarsa'
FROM points_ledger l
WHERE l.delta > 0 AND l.expires_at < now() AND l.expires_at > now() - interval '1 day'
GROUP BY l.patient_id HAVING sum(l.delta) > 0;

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
