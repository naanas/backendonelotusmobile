-- ---- Komisi (TR-12, OW-09) ----
-- name: ListBookings :many
SELECT b.*, s.name AS service_name, s.duration_min AS service_duration,
  p.number AS patient_number, p.name AS patient_name, p.birth_date AS patient_birth_date, p.gender AS patient_gender,
  p.phone AS patient_phone, iv.status AS dp_status
FROM bookings b JOIN services s ON s.id = b.service_id
LEFT JOIN patients p ON p.id = b.patient_id
LEFT JOIN invoices iv ON iv.id = b.dp_invoice_id
WHERE (sqlc.narg(branch_id)::uuid IS NULL OR b.branch_id = sqlc.narg(branch_id)::uuid)
  AND (sqlc.narg(patient_id)::uuid IS NULL OR b.patient_id = sqlc.narg(patient_id)::uuid)
  AND (sqlc.narg(status)::text IS NULL OR b.status::text = sqlc.narg(status)::text)
ORDER BY b.requested_start DESC LIMIT 200;

-- name: GetBookingForUpdate :one
SELECT * FROM bookings WHERE id = $1 FOR UPDATE;

-- name: CreateBooking :one
INSERT INTO bookings (source, branch_id, patient_id, guest, service_id, location_type, address, preferred_staff_id, requested_start, note)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING *;

-- name: SetBookingStatus :one
UPDATE bookings SET status = $2, proposed_start = coalesce(sqlc.narg(proposed_start), proposed_start),
  reject_reason = coalesce(sqlc.narg(reason), reject_reason), session_id = coalesce(sqlc.narg(session_id), session_id),
  responded_by = sqlc.narg(responded_by), responded_at = now()
WHERE id = $1 RETURNING *;

-- name: SetBookingPatient :exec
UPDATE bookings SET patient_id = $2 WHERE id = $1;

-- name: ExpireBookings :many
UPDATE bookings SET status = 'expired'
WHERE status IN ('pending', 'proposed') AND requested_start < now()
  -- Hanya booking pasien dari aplikasi mobile yang hangus. Booking web booking / staf tidak (masa transisi):
  -- admin tetap bisa menyetujui walau jamnya lewat (pasien bisa datang), dan pasien baru tetap mendapat No. Pasien.
  AND source = 'patient_app'
RETURNING id;

-- name: ActiveBookingsOfPatient :one
SELECT count(*)::int FROM bookings WHERE patient_id = $1 AND status IN ('pending', 'proposed', 'accepted') AND requested_start > now();

-- name: FindPatientByPhone :one
SELECT * FROM patients WHERE phone = $1 AND merged_into_id IS NULL ORDER BY created_at LIMIT 1;

-- name: SetSessionBooking :exec
UPDATE sessions SET booking_id = $2 WHERE id = $1;
