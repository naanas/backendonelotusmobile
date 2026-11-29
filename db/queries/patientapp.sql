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
-- Riwayat jadwal pasien (Jadwal saya → Riwayat): sesi yang sudah selesai.
-- name: PatientPemeriksaan :many
-- Riwayat pemeriksaan versi pasien: tanpa analisa, penyebab & rontgen (catatan internal terapis).
SELECT id, coalesce(record_date, (created_at AT TIME ZONE 'Asia/Jakarta')::date)::date AS tanggal,
  complaint, treatment, calming_area, conclusion, therapist_name
FROM pemeriksaan WHERE patient_id = $1
ORDER BY tanggal DESC, id DESC LIMIT 100;

-- name: PatientInvoices :many
SELECT * FROM invoices WHERE patient_id = $1 AND status <> 'draft'
  AND (sqlc.narg(statuses)::text[] IS NULL OR status::text = ANY (sqlc.narg(statuses)::text[]))
ORDER BY created_at DESC LIMIT 100;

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
