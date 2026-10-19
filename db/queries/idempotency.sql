-- Idempotency-Key (§9): baris dipesan dulu, respons disimpan setelah aksi berhasil. Berlaku 24 jam.
-- name: ReserveIdempotencyKey :one
INSERT INTO idempotency_keys (key, subject_id, method, path, request_hash)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (subject_id, key) DO UPDATE SET method = excluded.method, path = excluded.path,
  request_hash = excluded.request_hash, status_code = NULL, response_body = NULL, created_at = now()
WHERE idempotency_keys.created_at < now() - interval '24 hours'
RETURNING true::bool;

-- name: GetIdempotencyKey :one
SELECT * FROM idempotency_keys WHERE subject_id = $1 AND key = $2;

-- name: SaveIdempotencyResponse :exec
UPDATE idempotency_keys SET status_code = $3, response_body = $4 WHERE subject_id = $1 AND key = $2;

-- name: DeleteIdempotencyKey :exec
DELETE FROM idempotency_keys WHERE subject_id = $1 AND key = $2;
