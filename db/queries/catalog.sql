-- name: ListBodyAreas :many
SELECT code, name FROM body_areas WHERE is_active ORDER BY sort_order, code;

-- name: BodyAreaExists :one
SELECT EXISTS (SELECT 1 FROM body_areas WHERE code = $1 AND is_active)::bool;

-- name: ListServices :many
SELECT s.*, coalesce(array_agg(sb.branch_id) FILTER (WHERE sb.branch_id IS NOT NULL), '{}')::uuid[] AS branch_ids
FROM services s LEFT JOIN service_branches sb ON sb.service_id = s.id
WHERE (sqlc.narg(branch_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM service_branches x WHERE x.service_id = s.id AND x.branch_id = sqlc.narg(branch_id)::uuid))
  AND (sqlc.arg(include_inactive)::bool OR s.is_active)
GROUP BY s.id
ORDER BY s.name;

-- name: CreateService :one
INSERT INTO services (name, category, duration_min, price, price_per_extra_point, injury_surcharge, member_price,
  home_visit_allowed, is_active)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING *;

-- name: GetServiceForUpdate :one
SELECT * FROM services WHERE id = $1 FOR UPDATE;

-- name: UpdateService :one
UPDATE services SET name = $2, category = $3, duration_min = $4, price = $5, price_per_extra_point = $6,
  injury_surcharge = $7, member_price = $8, home_visit_allowed = $9, is_active = $10
WHERE id = $1 RETURNING *;

-- name: InsertPriceHistory :exec
INSERT INTO service_price_history (service_id, price, price_per_extra_point, injury_surcharge, member_price, changed_by)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ClearServiceBranches :exec
DELETE FROM service_branches WHERE service_id = $1;

-- name: AddServiceBranch :exec
INSERT INTO service_branches (service_id, branch_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: ListBranchesFor :many
SELECT * FROM branches WHERE id = ANY (sqlc.arg(ids)::uuid[]) ORDER BY name;

-- name: ListAllRooms :many
SELECT * FROM rooms WHERE branch_id = ANY (sqlc.arg(ids)::uuid[]) AND is_active ORDER BY name;

-- name: RotateIntakeToken :one
UPDATE branches SET intake_token = $2 WHERE id = $1 RETURNING intake_token;

-- name: GetBranchByIntakeToken :one
SELECT * FROM branches WHERE intake_token = $1 AND is_active;

-- name: ListTemplates :many
SELECT * FROM templates WHERE (sqlc.arg(include_inactive)::bool OR is_active) ORDER BY kind, service_id NULLS FIRST, key;

-- name: CreateTemplate :one
INSERT INTO templates (kind, service_id, key, title, content, is_active) VALUES ($1, $2, $3, $4, $5, $6) RETURNING *;

-- name: UpdateTemplate :one
UPDATE templates SET kind = $2, service_id = $3, key = $4, title = $5, content = $6, is_active = $7, updated_at = now()
WHERE id = $1 RETURNING *;
