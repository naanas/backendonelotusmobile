-- name: ListNotifications :many
SELECT * FROM notifications
WHERE recipient_type = $1 AND recipient_id = $2 AND deleted_at IS NULL
  AND created_at > now() - interval '90 days'
  AND (NOT sqlc.arg(unread_only)::boolean OR read_at IS NULL)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(lim);

-- name: MarkNotificationRead :execrows
UPDATE notifications SET read_at = COALESCE(read_at, now())
WHERE id = $1 AND recipient_type = $2 AND recipient_id = $3 AND deleted_at IS NULL;

-- name: MarkAllNotificationsRead :exec
UPDATE notifications SET read_at = now()
WHERE recipient_type = $1 AND recipient_id = $2 AND read_at IS NULL AND deleted_at IS NULL;

-- name: DeleteNotification :execrows
UPDATE notifications SET deleted_at = now()
WHERE id = $1 AND recipient_type = $2 AND recipient_id = $3 AND deleted_at IS NULL;

-- name: CreateNotification :exec
INSERT INTO notifications (recipient_type, recipient_id, type, title, body, deep_link, data)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListNotificationPrefs :many
SELECT type, enabled FROM notification_prefs WHERE subject_type = $1 AND subject_id = $2;

-- name: UpsertNotificationPref :exec
INSERT INTO notification_prefs (subject_type, subject_id, type, enabled) VALUES ($1, $2, $3, $4)
ON CONFLICT (subject_type, subject_id, type) DO UPDATE SET enabled = EXCLUDED.enabled;

-- name: GetQuietHours :one
SELECT * FROM quiet_hours WHERE subject_type = $1 AND subject_id = $2;

-- name: UpsertQuietHours :exec
INSERT INTO quiet_hours (subject_type, subject_id, starts, ends, enabled) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (subject_type, subject_id) DO UPDATE SET starts = EXCLUDED.starts, ends = EXCLUDED.ends, enabled = EXCLUDED.enabled;
