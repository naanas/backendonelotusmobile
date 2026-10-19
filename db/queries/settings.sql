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

-- name: CreatePackage :one
INSERT INTO packages (name, session_count, valid_days, price, is_active) VALUES ($1, $2, $3, $4, $5) RETURNING *;

-- name: GetPackageForUpdate :one
SELECT * FROM packages WHERE id = $1 FOR UPDATE;

-- name: GetPackage :one
SELECT * FROM packages WHERE id = $1;

-- name: UpdatePackage :one
UPDATE packages SET name = $2, session_count = $3, valid_days = $4, price = $5, is_active = $6 WHERE id = $1 RETURNING *;

-- name: ClearPackageLinks :exec
WITH a AS (DELETE FROM package_services WHERE package_services.package_id = $1)
DELETE FROM package_branches WHERE package_branches.package_id = $1;

-- name: AddPackageService :exec
INSERT INTO package_services (package_id, service_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: AddPackageBranch :exec
INSERT INTO package_branches (package_id, branch_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- ---- Voucher (OW-13) ----
-- name: ListVouchers :many
SELECT v.*,
  (SELECT count(*) FROM voucher_redemptions r WHERE r.voucher_id = v.id)::int AS use_count,
  (SELECT coalesce(sum(amount), 0) FROM voucher_redemptions r WHERE r.voucher_id = v.id)::bigint AS use_total
FROM vouchers v ORDER BY v.created_at DESC;

-- name: CreateVoucher :one
INSERT INTO vouchers (code, type, value, min_amount, service_ids, branch_ids, starts_at, ends_at, quota_total, quota_per_patient, is_active)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id;

-- name: UpdateVoucher :one
UPDATE vouchers SET code = $2, type = $3, value = $4, min_amount = $5, service_ids = $6, branch_ids = $7, starts_at = $8,
  ends_at = $9, quota_total = $10, quota_per_patient = $11, is_active = $12
WHERE id = $1 RETURNING id;

-- name: GetVoucherByCode :one
SELECT * FROM vouchers WHERE code = sqlc.arg(code)::text;

-- name: GetVoucherForUpdate :one
SELECT * FROM vouchers WHERE id = $1 FOR UPDATE;

-- name: VoucherUsage :one
SELECT (SELECT count(*) FROM voucher_redemptions r WHERE r.voucher_id = $1)::int AS total,
       (SELECT count(*) FROM voucher_redemptions r WHERE r.voucher_id = $1 AND r.patient_id = $2)::int AS by_patient;

-- ---- Aturan komisi (OW-10) ----
-- name: ListCommissionRules :many
SELECT * FROM commission_rules ORDER BY effective_from DESC, created_at DESC;

-- name: CreateCommissionRule :one
INSERT INTO commission_rules (scope, service_id, staff_id, type, value, effective_from, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: UpdateCommissionRule :one
UPDATE commission_rules SET scope = $2, service_id = $3, staff_id = $4, type = $5, value = $6, effective_from = $7
WHERE id = $1 RETURNING *;

-- Aturan paling spesifik (terapis+layanan → layanan → umum) yang berlaku pada tanggal itu.
-- name: MatchCommissionRule :one
SELECT * FROM commission_rules
WHERE scope = $1 AND effective_from <= sqlc.arg(on_date)::date
  AND (service_id IS NULL OR service_id = sqlc.narg(service_id)::uuid)
  AND (staff_id IS NULL OR staff_id = sqlc.narg(staff_id)::uuid)
ORDER BY (staff_id IS NOT NULL AND service_id IS NOT NULL) DESC, (service_id IS NOT NULL) DESC, (staff_id IS NOT NULL) DESC,
  effective_from DESC
LIMIT 1;

-- ---- Pengumuman (OW-15) ----
-- staff_role[] dibaca/ditulis sebagai text[] (pgx tidak kenal array enum).
-- name: ListAnnouncements :many
SELECT id, title, body, roles::text[] AS roles, branch_ids, send_at, sent_at, created_by, created_at FROM announcements ORDER BY send_at DESC LIMIT 100;

-- name: CreateAnnouncement :one
INSERT INTO announcements (title, body, roles, branch_ids, send_at, created_by)
VALUES ($1, $2, sqlc.arg(roles)::text[]::staff_role[], $3, $4, $5) RETURNING id, title, body, roles::text[] AS roles, branch_ids, send_at, sent_at, created_by, created_at;

-- name: UpdateAnnouncement :one
UPDATE announcements SET title = $2, body = $3, roles = sqlc.arg(roles)::text[]::staff_role[], branch_ids = $4, send_at = $5
WHERE id = $1 AND sent_at IS NULL RETURNING id, title, body, roles::text[] AS roles, branch_ids, send_at, sent_at, created_by, created_at;

-- name: DueAnnouncements :many
SELECT id, title, body, roles::text[] AS roles, branch_ids, send_at, sent_at, created_by, created_at FROM announcements WHERE sent_at IS NULL AND send_at <= now() FOR UPDATE SKIP LOCKED;

-- name: MarkAnnouncementSent :exec
UPDATE announcements SET sent_at = now() WHERE id = $1;

-- name: StaffForAnnouncement :many
SELECT DISTINCT s.id FROM staff s JOIN staff_roles r ON r.staff_id = s.id
WHERE s.status = 'active' AND r.role::text = ANY (sqlc.arg(roles)::text[])
  AND (sqlc.narg(branch_ids)::uuid[] IS NULL OR r.branch_id = ANY (sqlc.narg(branch_ids)::uuid[]));

-- ---- Cabang (OW-17) ----
-- name: CreateBranch :one
INSERT INTO branches (code, name, address, lat, lng, phone_wa, opening_hours, checkin_radius_m, transport_rate_per_km, is_active)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- name: UpdateBranch :one
UPDATE branches SET code = $2, name = $3, address = $4, lat = $5, lng = $6, phone_wa = $7, opening_hours = $8,
  checkin_radius_m = $9, transport_rate_per_km = $10, is_active = $11
WHERE id = $1 RETURNING *;

-- name: UpsertRoom :one
INSERT INTO rooms (id, branch_id, name, capacity, is_active) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (id) DO UPDATE SET name = excluded.name, capacity = excluded.capacity, is_active = excluded.is_active
RETURNING *;

-- name: DeactivateMissingRooms :exec
UPDATE rooms SET is_active = false WHERE branch_id = $1 AND NOT (id = ANY (sqlc.arg(keep)::uuid[]));

-- name: AllBranches :many
SELECT * FROM branches ORDER BY name;

-- ---- app_config ----
-- name: SetAppConfig :exec
INSERT INTO app_config (key, value, updated_by, updated_at) VALUES ($1, $2, $3, now())
ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_by = excluded.updated_by, updated_at = now();
