-- Daftar pasien (TR-06, KS-03, OW-03) + kolom ringkas untuk PatientListItem.
-- name: ListPatients :many
SELECT p.id, p.number, p.name, p.birth_date, p.gender, p.phone, p.is_archived, p.created_at,
       coalesce(x.last_visit_at, 'epoch')::timestamptz AS last_visit_at,  -- epoch = belum pernah
       coalesce(inj.title, '')::text AS active_injury,
       coalesce(pk.name, '')::text AS package_name, coalesce(pk.remaining, 0)::int AS package_remaining,
       coalesce(un.has_unpaid, false)::bool AS has_unpaid
FROM patients p
LEFT JOIN LATERAL (
  SELECT greatest(
    (SELECT max(s.scheduled_start) FROM sessions s WHERE s.patient_id = p.id AND s.status = 'completed'),
    (SELECT max(lr.record_date)::timestamptz FROM legacy_records lr WHERE lr.patient_id = p.id)) AS last_visit_at
) x ON true
LEFT JOIN LATERAL (
  SELECT i.title FROM injuries i WHERE i.patient_id = p.id AND i.resolved_on IS NULL
  ORDER BY i.first_seen_on DESC LIMIT 1
) inj ON true
LEFT JOIN LATERAL (
  SELECT pg.name, po.sessions_total - po.sessions_used AS remaining
  FROM package_ownerships po JOIN packages pg ON pg.id = po.package_id
  WHERE po.patient_id = p.id AND po.status = 'active' ORDER BY po.expires_on LIMIT 1
) pk ON true
LEFT JOIN LATERAL (
  SELECT true AS has_unpaid FROM invoices iv
  WHERE iv.patient_id = p.id AND iv.status IN ('unpaid', 'awaiting_payment', 'partially_paid') LIMIT 1
) un ON true
WHERE p.merged_into_id IS NULL
  AND p.is_archived = sqlc.arg(archived)::bool
  AND (sqlc.narg(q_name)::text IS NULL OR p.name ILIKE sqlc.narg(q_name)::text
       OR p.number = sqlc.narg(q_number)::int OR p.phone_last4 = sqlc.narg(q_phone4)::text)
  AND (sqlc.narg(therapist_id)::uuid IS NULL
       OR EXISTS (SELECT 1 FROM sessions s WHERE s.patient_id = p.id AND s.therapist_id = sqlc.narg(therapist_id)::uuid))
  AND (sqlc.narg(branch_id)::uuid IS NULL OR p.home_branch_id = sqlc.narg(branch_id)::uuid
       OR EXISTS (SELECT 1 FROM sessions s WHERE s.patient_id = p.id AND s.branch_id = sqlc.narg(branch_id)::uuid))
  AND (sqlc.narg(filter)::text IS NULL
       OR (sqlc.narg(filter)::text = 'active_month' AND x.last_visit_at >= date_trunc('month', now() AT TIME ZONE 'Asia/Jakarta') AT TIME ZONE 'Asia/Jakarta')
       OR (sqlc.narg(filter)::text = 'inactive_30d' AND x.last_visit_at < now() - interval '30 days')
       OR (sqlc.narg(filter)::text = 'package_low' AND pk.remaining <= sqlc.arg(package_low)::int)
       OR (sqlc.narg(filter)::text = 'has_package' AND pk.name IS NOT NULL)
       OR (sqlc.narg(filter)::text = 'unpaid' AND un.has_unpaid))
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (p.created_at, p.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY p.created_at DESC, p.id DESC
LIMIT sqlc.arg(lim);

-- name: GetPatient :one
SELECT * FROM patients WHERE id = $1;

-- name: GetPatientForUpdate :one
SELECT * FROM patients WHERE id = $1 FOR UPDATE;

-- Terapis hanya melihat pasien yang pernah/akan ditanganinya (§5 patients.read ◐).
-- name: PatientAssignedTo :one
SELECT EXISTS (SELECT 1 FROM sessions WHERE patient_id = $1 AND therapist_id = $2)::bool;

-- name: LatestConsent :one
SELECT id, patient_id, policy_version, health_data, reminders, promo, source, accepted_at FROM consents WHERE patient_id = $1 ORDER BY accepted_at DESC LIMIT 1;

-- name: InsertConsent :exec
INSERT INTO consents (patient_id, policy_version, health_data, reminders, promo, source, ip, user_agent)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- Kandidat ganda: tanggal lahir sama (nama dibandingkan trigram di Go) atau HP sama.
-- name: DuplicateCandidates :many
SELECT id, number, name, birth_date, gender, phone, is_archived
FROM patients
WHERE merged_into_id IS NULL
  AND (sqlc.narg(exclude_id)::uuid IS NULL OR id <> sqlc.narg(exclude_id)::uuid)
  AND (birth_date = sqlc.arg(birth_date)::date OR (sqlc.narg(phone)::text IS NOT NULL AND phone = sqlc.narg(phone)::text))
ORDER BY number
LIMIT 200;

-- name: CreatePatient :one
INSERT INTO patients (id, name, birth_date, birth_place, gender, phone, address, address_lat, address_lng,
  emergency_contact, height_cm, weight_kg, occupation, hobby, referral_source, medical_alert, home_branch_id,
  promo_opt_in, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
RETURNING *;

-- name: UpdatePatient :one
UPDATE patients SET name = $2, birth_date = $3, birth_place = $4, gender = $5, phone = $6, address = $7,
  address_lat = $8, address_lng = $9, emergency_contact = $10, height_cm = $11, weight_kg = $12,
  occupation = $13, hobby = $14, referral_source = $15, medical_alert = $16
WHERE id = $1
RETURNING *;

-- name: SetPatientArchived :one
UPDATE patients SET is_archived = sqlc.arg(archived)::bool,
  archived_at = CASE WHEN sqlc.arg(archived)::bool THEN now() END,
  archived_by = CASE WHEN sqlc.arg(archived)::bool THEN sqlc.narg(actor)::uuid END
WHERE id = $1
RETURNING *;

-- name: MarkPatientMerged :exec
UPDATE patients SET merged_into_id = $2, is_archived = true, archived_at = now(), archived_by = $3 WHERE id = $1;

-- name: ListLegacyRecords :many
SELECT * FROM legacy_records WHERE patient_id = $1 ORDER BY record_date DESC NULLS LAST, id DESC;

-- name: ListActiveInjuries :many
SELECT * FROM injuries WHERE patient_id = $1 AND resolved_on IS NULL ORDER BY first_seen_on DESC;

-- name: PainTrend :many
SELECT (s.scheduled_start AT TIME ZONE 'Asia/Jakarta')::date AS day, r.pain_before, r.pain_after
FROM session_records r JOIN sessions s ON s.id = r.session_id
WHERE s.patient_id = $1 AND r.deleted_at IS NULL AND r.pain_before IS NOT NULL
ORDER BY s.scheduled_start DESC LIMIT 12;

-- name: ListPatientPackages :many
SELECT po.*, pg.name AS package_name
FROM package_ownerships po JOIN packages pg ON pg.id = po.package_id
WHERE po.patient_id = $1 ORDER BY (po.status = 'active') DESC, po.expires_on DESC;

-- name: PointsBalance :one
SELECT coalesce((SELECT balance FROM v_points_balance WHERE patient_id = $1), 0)::int;

-- name: UnpaidSummary :one
SELECT coalesce(sum(balance), 0)::bigint AS total,
       coalesce(bool_or(issued_at < now() - interval '7 days'), false)::bool AS over_7d
FROM invoices WHERE patient_id = $1 AND status IN ('unpaid', 'awaiting_payment', 'partially_paid');

-- name: ActiveProgram :one
SELECT ep.id, ep.starts_on, ep.ends_on,
  (SELECT count(*) FROM exercise_logs l JOIN exercise_program_items i ON i.id = l.program_item_id
   WHERE i.program_id = ep.id AND l.done)::int AS done_logs,
  (SELECT coalesce(sum(i.per_day), 0) FROM exercise_program_items i WHERE i.program_id = ep.id)::int AS per_day_total,
  EXISTS (SELECT 1 FROM exercise_logs l JOIN exercise_program_items i ON i.id = l.program_item_id
          WHERE i.program_id = ep.id AND l.pain_flag AND l.log_date >= current_date - 7)::bool AS pain_flag
FROM exercise_programs ep
WHERE ep.patient_id = $1 AND ep.status = 'active'
ORDER BY ep.starts_on DESC LIMIT 1;

-- name: LastVisit :one
SELECT coalesce(greatest(
  (SELECT max(s.scheduled_start) FROM sessions s WHERE s.patient_id = $1 AND s.status = 'completed'),
  (SELECT max(lr.record_date)::timestamptz FROM legacy_records lr WHERE lr.patient_id = $1)),
  'epoch')::timestamptz;  -- epoch = belum pernah
