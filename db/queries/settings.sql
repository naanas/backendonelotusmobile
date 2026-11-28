-- ---- Paket (OW-12) ----
-- name: ListPackages :many
SELECT p.*,
  coalesce((SELECT array_agg(service_id) FROM package_services x WHERE x.package_id = p.id), '{}')::uuid[] AS service_ids,
  coalesce((SELECT array_agg(branch_id) FROM package_branches x WHERE x.package_id = p.id), '{}')::uuid[] AS branch_ids,
  coalesce((SELECT min(s.price) FROM package_services x JOIN services s ON s.id = x.service_id WHERE x.package_id = p.id), 0)::bigint AS single_price
FROM packages p
WHERE (sqlc.arg(include_inactive)::bool OR p.is_active)
  AND (sqlc.narg(branch_id)::uuid IS NULL OR EXISTS (SELECT 1 FROM package_branches x WHERE x.package_id = p.id AND x.branch_id = sqlc.narg(branch_id)::uuid))
ORDER BY p.name;

-- name: GetPackage :one
SELECT * FROM packages WHERE id = $1;
