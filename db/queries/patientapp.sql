-- ---- OTP & akun pasien (§4) ----
-- name: LatestOtp :one
SELECT * FROM otp_codes WHERE phone = $1 AND purpose = $2 ORDER BY created_at DESC LIMIT 1;

-- name: OtpSentLastHour :one
SELECT count(*)::int FROM otp_codes WHERE phone = $1 AND created_at > now() - interval '1 hour';

-- name: CreateOtp :exec
INSERT INTO otp_codes (phone, purpose, code_hash, expires_at) VALUES ($1, $2, $3, $4);

-- name: OtpAttempt :one
UPDATE otp_codes SET attempts = attempts + 1 WHERE id = $1 RETURNING attempts;

-- name: ConsumeOtp :exec
UPDATE otp_codes SET consumed_at = now() WHERE id = $1;

-- name: GetPatientAccount :one
SELECT * FROM patient_accounts WHERE id = $1;

-- name: GetPatientAccountByPhone :one
SELECT * FROM patient_accounts WHERE phone = $1;

-- name: UpsertPatientAccount :one
INSERT INTO patient_accounts (phone, last_login_at) VALUES ($1, now())
ON CONFLICT (phone) DO UPDATE SET last_login_at = now(), deleted_at = NULL
RETURNING *;

-- name: LinkPatientAccount :exec
UPDATE patient_accounts SET patient_id = $2, link_failed_attempts = 0 WHERE id = $1;

-- name: LinkFailed :one
UPDATE patient_accounts SET link_failed_attempts = link_failed_attempts + 1 WHERE id = $1 RETURNING link_failed_attempts;

-- name: PatientsByPhone :many
SELECT id, name, birth_date FROM patients WHERE phone = $1 AND merged_into_id IS NULL AND NOT is_archived ORDER BY number;

-- name: PatientLinkedTo :one
SELECT EXISTS (SELECT 1 FROM patient_accounts WHERE patient_id = $1 AND deleted_at IS NULL)::bool;

-- name: DeletePatientAccount :exec
-- Akun dihapus: lepas sambungan ke data pasien (data medis tetap di patients; daftar ulang wajib hubungkan data lagi).
UPDATE patient_accounts SET deleted_at = now(), patient_id = NULL, password_hash = NULL WHERE id = $1;

-- name: UpdatePatientProfile :one
UPDATE patients SET name = $2, birth_place = $3, address = $4, height_cm = $5, weight_kg = $6, occupation = $7, hobby = $8,
  emergency_contact = $9, promo_opt_in = $10
WHERE id = $1 RETURNING *;

-- name: SetPatientPhone :exec
UPDATE patients SET phone = $2 WHERE id = $1;

-- name: SetAccountPhone :exec
UPDATE patient_accounts SET phone = $2 WHERE id = $1;

-- ---- alamat ----
-- name: ListPatientAddresses :many
SELECT * FROM patient_addresses WHERE patient_id = $1 ORDER BY is_default DESC, created_at;

-- name: CreatePatientAddress :one
INSERT INTO patient_addresses (patient_id, label, address, lat, lng, landmark, is_default) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- name: UpdatePatientAddress :one
UPDATE patient_addresses SET label = $3, address = $4, lat = $5, lng = $6, landmark = $7, is_default = $8
WHERE id = $1 AND patient_id = $2 RETURNING *;

-- name: DeletePatientAddress :execrows
DELETE FROM patient_addresses WHERE id = $1 AND patient_id = $2;

-- name: ClearDefaultAddress :exec
UPDATE patient_addresses SET is_default = false WHERE patient_id = $1 AND id <> $2;

-- name: ActiveBranches :many
SELECT * FROM branches WHERE is_active ORDER BY name;

-- ---- sesi versi pasien ----
-- name: PatientCompletedSessions :many
SELECT se.id, se.scheduled_start, sv.name AS service_name, coalesce(st.name, '')::text AS therapist_name,
  r.pain_before, r.pain_after, coalesce(r.treatments, '{}')::text[] AS treatments, r.conclusion,
  coalesce((SELECT ep.id FROM exercise_programs ep WHERE ep.session_id = se.id ORDER BY ep.created_at DESC LIMIT 1),
    '00000000-0000-0000-0000-000000000000')::uuid AS program_id  -- nol = tidak ada program
FROM sessions se JOIN services sv ON sv.id = se.service_id LEFT JOIN staff st ON st.id = se.therapist_id
LEFT JOIN session_records r ON r.session_id = se.id AND r.deleted_at IS NULL
WHERE se.patient_id = $1 AND se.status = 'completed'
  AND (sqlc.narg(session_id)::uuid IS NULL OR se.id = sqlc.narg(session_id)::uuid)
ORDER BY se.scheduled_start DESC LIMIT 100;

-- name: NextPatientSession :one
SELECT id FROM sessions WHERE patient_id = $1 AND status IN ('scheduled', 'pending_confirmation', 'arrived') AND scheduled_end > now()
ORDER BY scheduled_start LIMIT 1;

-- name: InjuryRecovery :many
SELECT i.*, count(r.session_id)::int AS sessions,
  coalesce((array_agg(r.pain_before ORDER BY se.scheduled_start) FILTER (WHERE r.pain_before IS NOT NULL))[1], -1)::int AS pain_first,
  coalesce((array_agg(r.pain_after ORDER BY se.scheduled_start DESC) FILTER (WHERE r.pain_after IS NOT NULL))[1], -1)::int AS pain_last
FROM injuries i LEFT JOIN session_records r ON r.injury_id = i.id AND r.deleted_at IS NULL
LEFT JOIN sessions se ON se.id = r.session_id
WHERE i.patient_id = $1 AND i.resolved_on IS NULL GROUP BY i.id ORDER BY i.first_seen_on DESC;

-- name: FirstUnpaid :one
SELECT id, balance FROM invoices WHERE patient_id = $1 AND status IN ('unpaid', 'awaiting_payment', 'partially_paid') AND balance > 0
ORDER BY created_at LIMIT 1;

-- name: PatientInvoices :many
SELECT * FROM invoices WHERE patient_id = $1 AND status <> 'draft'
  AND (sqlc.narg(statuses)::text[] IS NULL OR status::text = ANY (sqlc.narg(statuses)::text[]))
ORDER BY created_at DESC LIMIT 100;

-- ---- latihan ----
-- name: ListExercises :many
SELECT * FROM exercises WHERE status = 'approved' OR (sqlc.arg(all_statuses)::bool AND status <> 'archived')
  OR proposed_by = sqlc.narg(proposer)::uuid ORDER BY name;

-- name: GetExercise :one
SELECT * FROM exercises WHERE id = $1;

-- name: CreateExercise :one
INSERT INTO exercises (name, body_area_codes, level, video_url, steps, default_sets, default_reps, default_duration_sec, warnings, status, proposed_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING *;

-- name: UpdateExercise :one
UPDATE exercises SET name = $2, body_area_codes = $3, level = $4, video_url = $5, steps = $6, default_sets = $7, default_reps = $8,
  default_duration_sec = $9, warnings = $10, status = $11 WHERE id = $1 RETURNING *;

-- name: SetExerciseStatus :exec
UPDATE exercises SET status = $2 WHERE id = $1;

-- name: CreateProgram :one
INSERT INTO exercise_programs (patient_id, session_id, staff_id, starts_on, ends_on, note, sent_at) VALUES ($1, $2, $3, $4, $5, $6, now()) RETURNING *;

-- name: AddProgramItem :exec
INSERT INTO exercise_program_items (program_id, exercise_id, sets, reps, duration_sec, per_day, sort_order) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: EndOtherPrograms :exec
UPDATE exercise_programs SET status = 'ended' WHERE patient_id = $1 AND id <> $2 AND status = 'active';

-- name: PatientPrograms :many
SELECT ep.*, st.name AS therapist_name FROM exercise_programs ep JOIN staff st ON st.id = ep.staff_id
WHERE ep.patient_id = $1 ORDER BY (ep.status = 'active') DESC, ep.starts_on DESC LIMIT 20;

-- name: ProgramItems :many
SELECT it.*, ex.name AS exercise_name, ex.body_area_codes, ex.level, ex.video_url, ex.steps, ex.default_sets, ex.default_reps,
  ex.default_duration_sec, ex.warnings, ex.status AS exercise_status,
  EXISTS (SELECT 1 FROM exercise_logs l WHERE l.program_item_id = it.id AND l.log_date = sqlc.arg(today)::date AND l.done)::bool AS done_today,
  (SELECT count(*) FROM exercise_logs l WHERE l.program_item_id = it.id AND l.done AND l.log_date > sqlc.arg(today)::date - 7)::int AS done_week
FROM exercise_program_items it JOIN exercises ex ON ex.id = it.exercise_id
WHERE it.program_id = sqlc.arg(program_id) ORDER BY it.sort_order;

-- name: ProgramItemOwner :one
SELECT ep.patient_id, ep.staff_id, ep.status, ep.starts_on, ep.ends_on FROM exercise_program_items it JOIN exercise_programs ep ON ep.id = it.program_id
WHERE it.id = $1;

-- name: UpsertExerciseLog :exec
INSERT INTO exercise_logs (program_item_id, log_date, done, note, pain_flag) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (program_item_id, log_date) DO UPDATE SET done = excluded.done, note = excluded.note, pain_flag = excluded.pain_flag;

-- name: RescheduleBooking :exec
UPDATE bookings SET requested_start = $2, proposed_start = NULL, session_id = NULL WHERE id = $1;

-- name: SetPatientPassword :exec
UPDATE patient_accounts SET password_hash = $2, failed_login_count = 0, locked_until = NULL, deleted_at = NULL
WHERE id = $1;

-- name: CreatePatientAccountWithPassword :one
INSERT INTO patient_accounts (phone, password_hash, last_login_at) VALUES ($1, $2, now())
ON CONFLICT (phone) DO UPDATE SET password_hash = EXCLUDED.password_hash, last_login_at = now(), deleted_at = NULL,
  failed_login_count = 0, locked_until = NULL,
  -- Akun yang pernah dihapus mulai dari nol: tidak mewarisi sambungan data pasien lama (nomor bisa pindah tangan).
  patient_id = CASE WHEN patient_accounts.deleted_at IS NULL THEN patient_accounts.patient_id END
RETURNING *;

-- name: PatientLoginFailure :one
UPDATE patient_accounts SET
  failed_login_count = CASE WHEN failed_login_count + 1 >= 5 THEN 0 ELSE failed_login_count + 1 END,
  locked_until = CASE WHEN failed_login_count + 1 >= 5 THEN now() + interval '5 minutes' ELSE locked_until END
WHERE id = $1
RETURNING locked_until;

-- name: PatientLoginSuccess :exec
UPDATE patient_accounts SET failed_login_count = 0, locked_until = NULL, last_login_at = now() WHERE id = $1;

-- name: RehashPatientPassword :exec
UPDATE patient_accounts SET password_hash = $2 WHERE id = $1;
