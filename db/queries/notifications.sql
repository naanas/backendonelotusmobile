-- name: ListNotifications :many
SELECT * FROM notifications
WHERE recipient_type = $1 AND recipient_id = $2 AND deleted_at IS NULL
  AND created_at > now() - interval '90 days'
  AND (NOT sqlc.arg(unread_only)::boolean OR read_at IS NULL)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(lim);

-- name: MarkAllNotificationsRead :exec
UPDATE notifications SET read_at = now()
WHERE recipient_type = $1 AND recipient_id = $2 AND read_at IS NULL AND deleted_at IS NULL;

-- name: CreateNotification :exec
INSERT INTO notifications (recipient_type, recipient_id, type, title, body, deep_link, data)
VALUES ($1, $2, $3, $4, $5, $6, $7);
