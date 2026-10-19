-- ---- Komisi (TR-12, OW-09) ----
-- name: CommissionsForPeriod :many
SELECT c.*, s.name AS staff_name,
  ses.scheduled_start AS session_start, ses.location_type AS session_location, p.name AS patient_name
FROM commissions c JOIN staff s ON s.id = c.staff_id
LEFT JOIN sessions ses ON ses.id = c.session_id
LEFT JOIN patients p ON p.id = ses.patient_id
WHERE c.period = sqlc.arg(period)::date
  AND (sqlc.narg(staff_id)::uuid IS NULL OR c.staff_id = sqlc.narg(staff_id)::uuid)
  AND (sqlc.narg(branch_id)::uuid IS NULL OR ses.branch_id = sqlc.narg(branch_id)::uuid OR ses.branch_id IS NULL)
ORDER BY s.name, c.created_at;

-- name: SetCommissionStatus :many
UPDATE commissions SET status = sqlc.arg(status),
  approved_by = CASE WHEN sqlc.arg(status) = 'approved'::commission_status THEN sqlc.narg(actor)::uuid ELSE approved_by END,
  approved_at = CASE WHEN sqlc.arg(status) = 'approved'::commission_status THEN now() ELSE approved_at END,
  paid_at = CASE WHEN sqlc.arg(status) = 'paid'::commission_status THEN sqlc.narg(paid_at)::timestamptz ELSE paid_at END,
  paid_note = CASE WHEN sqlc.arg(status) = 'paid'::commission_status THEN sqlc.narg(note) ELSE paid_note END
WHERE period = sqlc.arg(period)::date AND status = sqlc.arg(from_status)
  AND (sqlc.narg(staff_ids)::uuid[] IS NULL OR staff_id = ANY (sqlc.narg(staff_ids)::uuid[]))
RETURNING staff_id;

-- name: SessionCommissionExists :one
SELECT EXISTS (SELECT 1 FROM commissions WHERE session_id = $1 AND refund_id IS NULL)::bool;

-- ---- Kas terapis (TR-11, KS-16) ----
-- name: TherapistCashPayments :many
SELECT y.id, y.amount, y.paid_at, y.collected_by, i.branch_id, p.name AS patient_name,
  (y.paid_at AT TIME ZONE 'Asia/Jakarta')::date AS business_date
FROM payments y JOIN invoices i ON i.id = y.invoice_id JOIN patients p ON p.id = i.patient_id
WHERE y.method = 'cash' AND y.status = 'succeeded' AND y.collected_at_location = 'home_visit'
  AND y.collected_by = sqlc.arg(therapist_id)
  AND (sqlc.narg(business_date)::date IS NULL OR (y.paid_at AT TIME ZONE 'Asia/Jakarta')::date = sqlc.narg(business_date)::date)
  AND y.paid_at > now() - interval '45 days'
ORDER BY y.paid_at DESC;

-- name: HandoversOfTherapist :many
SELECT * FROM cash_handovers WHERE therapist_id = $1 AND business_date > current_date - 45 ORDER BY business_date DESC;

-- name: CreateHandover :one
INSERT INTO cash_handovers (therapist_id, branch_id, business_date, amount_expected, payment_ids, status, cashier_id, handed_at)
VALUES ($1, $2, $3, $4, $5, 'handed_over', $6, now()) RETURNING *;

-- name: GetHandoverForUpdate :one
SELECT * FROM cash_handovers WHERE id = $1 FOR UPDATE;

-- name: ReceiveHandover :one
UPDATE cash_handovers SET amount_received = $2, status = $3, note = $4, cashier_id = $5, received_at = now()
WHERE id = $1 RETURNING *;

-- name: ListHandovers :many
SELECT h.*, s.name AS therapist_name FROM cash_handovers h JOIN staff s ON s.id = h.therapist_id
WHERE h.branch_id = sqlc.arg(branch_id)
  AND (sqlc.narg(status)::text IS NULL OR h.status::text = sqlc.narg(status)::text)
  AND (sqlc.narg(business_date)::date IS NULL OR h.business_date = sqlc.narg(business_date)::date)
ORDER BY h.business_date DESC, h.created_at DESC LIMIT 200;

-- name: OverdueHandovers :many
SELECT DISTINCT y.collected_by AS therapist_id, i.branch_id
FROM payments y JOIN invoices i ON i.id = y.invoice_id
WHERE y.method = 'cash' AND y.status = 'succeeded' AND y.collected_at_location = 'home_visit'
  AND (y.paid_at AT TIME ZONE 'Asia/Jakarta')::date < (now() AT TIME ZONE 'Asia/Jakarta')::date - 1
  AND y.paid_at > now() - interval '45 days'
  AND NOT EXISTS (SELECT 1 FROM cash_handovers h WHERE y.id = ANY (h.payment_ids));

-- ---- Tutup kas (KS-17) ----
-- name: DayPaymentsByMethod :many
SELECT y.method::text AS method, coalesce(sum(y.amount), 0)::bigint AS total
FROM payments y JOIN invoices i ON i.id = y.invoice_id
WHERE i.branch_id = $1 AND y.status = 'succeeded'
  AND (y.paid_at AT TIME ZONE 'Asia/Jakarta')::date = sqlc.arg(business_date)::date
  AND NOT (y.method = 'cash' AND y.collected_at_location = 'home_visit')
GROUP BY y.method;

-- name: DayRefundsCash :one
SELECT coalesce(sum(r.amount), 0)::bigint FROM refunds r JOIN invoices i ON i.id = r.invoice_id
WHERE i.branch_id = $1 AND r.status = 'processed' AND r.method = 'cash'
  AND (r.processed_at AT TIME ZONE 'Asia/Jakarta')::date = sqlc.arg(business_date)::date;

-- name: DayReceivedHandovers :one
SELECT coalesce(sum(amount_received), 0)::bigint FROM cash_handovers
WHERE branch_id = $1 AND status IN ('received', 'received_with_diff')
  AND (received_at AT TIME ZONE 'Asia/Jakarta')::date = sqlc.arg(business_date)::date;

-- name: DayOpenGatewayPayments :many
SELECT y.* FROM payments y JOIN invoices i ON i.id = y.invoice_id
WHERE i.branch_id = $1 AND y.status = 'pending' AND y.gateway IS NOT NULL
  AND (y.created_at AT TIME ZONE 'Asia/Jakarta')::date = sqlc.arg(business_date)::date;

-- name: CreateCashClosing :one
INSERT INTO cash_closings (branch_id, business_date, expected, counted_cash, difference, note, closed_by)
VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING *;

-- ---- Booking (KS-09, WB-03, PS-05) ----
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
RETURNING id;

-- name: ActiveBookingsOfPatient :one
SELECT count(*)::int FROM bookings WHERE patient_id = $1 AND status IN ('pending', 'proposed', 'accepted') AND requested_start > now();

-- name: FindPatientByPhone :one
SELECT * FROM patients WHERE phone = $1 AND merged_into_id IS NULL ORDER BY created_at LIMIT 1;

-- name: SetSessionBooking :exec
UPDATE sessions SET booking_id = $2 WHERE id = $1;
