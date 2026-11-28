-- name: ListServices :many
SELECT s.*, coalesce(array_agg(sb.branch_id) FILTER (WHERE sb.branch_id IS NOT NULL), '{}')::uuid[] AS branch_ids
FROM services s LEFT JOIN service_branches sb ON sb.service_id = s.id
WHERE (sqlc.narg(branch_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM service_branches x WHERE x.service_id = s.id AND x.branch_id = sqlc.narg(branch_id)::uuid))
  AND (sqlc.arg(include_inactive)::bool OR s.is_active)
GROUP BY s.id
ORDER BY s.name;

-- name: ListBranchesFor :many
SELECT * FROM branches WHERE id = ANY (sqlc.arg(ids)::uuid[]) ORDER BY name;

-- name: ListAllRooms :many
SELECT * FROM rooms WHERE branch_id = ANY (sqlc.arg(ids)::uuid[]) AND is_active ORDER BY name;
