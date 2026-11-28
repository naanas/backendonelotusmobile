-- Daftar pasien (TR-06, KS-03, OW-03) + kolom ringkas untuk PatientListItem.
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

-- name: ListPatientPackages :many
SELECT po.*, pg.name AS package_name
FROM package_ownerships po JOIN packages pg ON pg.id = po.package_id
WHERE po.patient_id = $1 ORDER BY (po.status = 'active') DESC, po.expires_on DESC;
