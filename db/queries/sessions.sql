-- Sesi + data tampilan (pasien, layanan, terapis, ruang, status tagihan, kelengkapan rekam).
-- name: GetSessionView :one
SELECT sqlc.embed(s), p.number AS patient_number, p.name AS patient_name, p.birth_date AS patient_birth_date,
       p.gender AS patient_gender, p.phone AS patient_phone, p.is_archived AS patient_archived,
       sv.name AS service_name, sv.duration_min AS service_duration,
       t.name AS therapist_name, r.name AS room_name, r.capacity AS room_capacity,
       iv.status AS invoice_status,
       (sr.session_id IS NOT NULL AND sr.deleted_at IS NULL AND sr.pain_before IS NOT NULL AND sr.pain_after IS NOT NULL
        AND cardinality(sr.treatments) > 0)::bool AS record_complete,
       (NOT EXISTS (SELECT 1 FROM sessions s2 WHERE s2.patient_id = s.patient_id AND s2.status = 'completed' AND s2.id <> s.id)
        AND NOT EXISTS (SELECT 1 FROM legacy_records lr WHERE lr.patient_id = s.patient_id))::bool AS is_new_patient
FROM sessions s
JOIN patients p ON p.id = s.patient_id
JOIN services sv ON sv.id = s.service_id
LEFT JOIN staff t ON t.id = s.therapist_id
LEFT JOIN rooms r ON r.id = s.room_id
LEFT JOIN invoices iv ON iv.session_id = s.id
LEFT JOIN session_records sr ON sr.session_id = s.id
WHERE s.id = $1;

-- Jadwal (urut waktu naik). Kursor = (scheduled_start, id) baris terakhir.
-- name: ListSessions :many
SELECT sqlc.embed(s), p.number AS patient_number, p.name AS patient_name, p.birth_date AS patient_birth_date,
       p.gender AS patient_gender, p.phone AS patient_phone, p.is_archived AS patient_archived,
       sv.name AS service_name, sv.duration_min AS service_duration,
       t.name AS therapist_name, r.name AS room_name, r.capacity AS room_capacity,
       iv.status AS invoice_status,
       (sr.session_id IS NOT NULL AND sr.deleted_at IS NULL AND sr.pain_before IS NOT NULL AND sr.pain_after IS NOT NULL
        AND cardinality(sr.treatments) > 0)::bool AS record_complete,
       (NOT EXISTS (SELECT 1 FROM sessions s2 WHERE s2.patient_id = s.patient_id AND s2.status = 'completed' AND s2.id <> s.id)
        AND NOT EXISTS (SELECT 1 FROM legacy_records lr WHERE lr.patient_id = s.patient_id))::bool AS is_new_patient
FROM sessions s
JOIN patients p ON p.id = s.patient_id
JOIN services sv ON sv.id = s.service_id
LEFT JOIN staff t ON t.id = s.therapist_id
LEFT JOIN rooms r ON r.id = s.room_id
LEFT JOIN invoices iv ON iv.session_id = s.id
LEFT JOIN session_records sr ON sr.session_id = s.id
WHERE (sqlc.narg(branch_id)::uuid IS NULL OR s.branch_id = sqlc.narg(branch_id)::uuid)
  AND (sqlc.narg(therapist_id)::uuid IS NULL OR s.therapist_id = sqlc.narg(therapist_id)::uuid)
  AND (sqlc.narg(patient_id)::uuid IS NULL OR s.patient_id = sqlc.narg(patient_id)::uuid)
  AND (sqlc.narg(statuses)::text[] IS NULL OR s.status::text = ANY (sqlc.narg(statuses)::text[]))  -- text[]: pgx tidak kenal array enum
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR s.scheduled_start >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR s.scheduled_start < sqlc.narg(to_at)::timestamptz)
  AND (sqlc.narg(needs_action)::bool IS NULL OR s.needs_action = sqlc.narg(needs_action)::bool)
  AND (sqlc.narg(after_at)::timestamptz IS NULL OR (s.scheduled_start, s.id) > (sqlc.narg(after_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY s.scheduled_start, s.id
LIMIT sqlc.arg(lim);

-- Riwayat sesi pasien (terbaru dulu).
-- name: ListPatientSessions :many
SELECT sqlc.embed(s), p.number AS patient_number, p.name AS patient_name, p.birth_date AS patient_birth_date,
       p.gender AS patient_gender, p.phone AS patient_phone, p.is_archived AS patient_archived,
       sv.name AS service_name, sv.duration_min AS service_duration,
       t.name AS therapist_name, r.name AS room_name, r.capacity AS room_capacity,
       iv.status AS invoice_status,
       (sr.session_id IS NOT NULL AND sr.deleted_at IS NULL AND sr.pain_before IS NOT NULL AND sr.pain_after IS NOT NULL
        AND cardinality(sr.treatments) > 0)::bool AS record_complete,
       false::bool AS is_new_patient
FROM sessions s
JOIN patients p ON p.id = s.patient_id
JOIN services sv ON sv.id = s.service_id
LEFT JOIN staff t ON t.id = s.therapist_id
LEFT JOIN rooms r ON r.id = s.room_id
LEFT JOIN invoices iv ON iv.session_id = s.id
LEFT JOIN session_records sr ON sr.session_id = s.id
WHERE s.patient_id = sqlc.arg(patient_id)
  AND (sqlc.narg(therapist_id)::uuid IS NULL OR s.therapist_id = sqlc.narg(therapist_id)::uuid)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (s.scheduled_start, s.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY s.scheduled_start DESC, s.id DESC
LIMIT sqlc.arg(lim);

-- name: GetSessionForUpdate :one
SELECT * FROM sessions WHERE id = $1 FOR UPDATE;

-- Kunci per (terapis, tanggal) saat membuat/memindah sesi (§8 Slot).
-- name: LockTherapistDay :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(lock_key)::text, 0));

-- Bentrok terapis: sesi aktif lain yang beririsan.
-- name: TherapistConflicts :one
SELECT count(*)::int FROM sessions
WHERE therapist_id = sqlc.arg(therapist_id)::uuid
  AND status IN ('pending_confirmation', 'scheduled', 'arrived', 'in_progress')
  AND scheduled_start < sqlc.arg(ends_at) AND scheduled_end > sqlc.arg(starts_at)
  AND (sqlc.narg(exclude_id)::uuid IS NULL OR id <> sqlc.narg(exclude_id)::uuid);

-- name: TherapistBlocked :one
SELECT (EXISTS (SELECT 1 FROM availability_blocks b WHERE b.staff_id = sqlc.arg(therapist_id)::uuid
                AND b.starts_at < sqlc.arg(ends_at) AND b.ends_at > sqlc.arg(starts_at))
     OR EXISTS (SELECT 1 FROM leave_requests l WHERE l.staff_id = sqlc.arg(therapist_id)::uuid AND l.status = 'approved'
                AND l.starts_at < sqlc.arg(ends_at) AND l.ends_at > sqlc.arg(starts_at)))::bool;

-- name: RoomLoad :one
SELECT count(*)::int FROM sessions
WHERE room_id = sqlc.arg(room_id)::uuid
  AND status IN ('pending_confirmation', 'scheduled', 'arrived', 'in_progress')
  AND scheduled_start < sqlc.arg(ends_at) AND scheduled_end > sqlc.arg(starts_at)
  AND (sqlc.narg(exclude_id)::uuid IS NULL OR id <> sqlc.narg(exclude_id)::uuid);

-- Semua sesi aktif cabang pada rentang (untuk hitung slot).
-- name: BusySessions :many
SELECT id, therapist_id, room_id, scheduled_start, scheduled_end FROM sessions
WHERE branch_id = $1 AND status IN ('pending_confirmation', 'scheduled', 'arrived', 'in_progress')
  AND scheduled_start < sqlc.arg(ends_at) AND scheduled_end > sqlc.arg(starts_at);

-- name: BusyBlocks :many
SELECT staff_id, starts_at, ends_at FROM availability_blocks
WHERE branch_id = $1 AND starts_at < sqlc.arg(ends_at) AND ends_at > sqlc.arg(starts_at);

-- name: BusyLeaves :many
SELECT staff_id, starts_at, ends_at FROM leave_requests
WHERE status = 'approved' AND starts_at < sqlc.arg(ends_at) AND ends_at > sqlc.arg(starts_at);

-- name: BranchTherapists :many
SELECT s.id, s.name FROM staff s JOIN staff_roles r ON r.staff_id = s.id
WHERE r.branch_id = $1 AND r.role = 'therapist' AND s.status = 'active'
ORDER BY s.name;

-- name: IsBranchTherapist :one
SELECT EXISTS (SELECT 1 FROM staff s JOIN staff_roles r ON r.staff_id = s.id
               WHERE s.id = $1 AND r.branch_id = $2 AND r.role = 'therapist' AND s.status = 'active')::bool;

-- name: ListRooms :many
SELECT * FROM rooms WHERE branch_id = $1 AND is_active ORDER BY name;

-- name: GetRoom :one
SELECT * FROM rooms WHERE id = $1;

-- name: GetBranch :one
SELECT * FROM branches WHERE id = $1;

-- name: GetService :one
SELECT * FROM services WHERE id = $1;

-- name: ServiceInBranch :one
SELECT EXISTS (SELECT 1 FROM service_branches WHERE service_id = $1 AND branch_id = $2)::bool;

-- name: CreateSession :one
INSERT INTO sessions (id, branch_id, patient_id, service_id, therapist_id, room_id, location_type, address,
  scheduled_start, scheduled_end, status, is_walk_in, arrived_at, price_snapshot, created_by, status_reason)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
RETURNING *;

-- name: RescheduleSession :one
UPDATE sessions SET therapist_id = $2, room_id = $3, scheduled_start = $4, scheduled_end = $5,
  needs_action = false, status_reason = coalesce(sqlc.narg(note), status_reason)
WHERE id = $1
RETURNING *;

-- name: SetSessionStatus :one
UPDATE sessions SET status = sqlc.arg(status),
  status_reason = coalesce(sqlc.narg(reason), status_reason),
  arrived_at = CASE WHEN sqlc.arg(status) = 'arrived'::session_status THEN coalesce(arrived_at, sqlc.arg(at)) ELSE arrived_at END,
  started_at = CASE WHEN sqlc.arg(status) = 'in_progress'::session_status THEN sqlc.arg(at) ELSE started_at END,
  ended_at = CASE WHEN sqlc.arg(status) = 'completed'::session_status THEN sqlc.arg(at) ELSE ended_at END
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: InsertStatusEvent :exec
INSERT INTO session_status_events (session_id, from_status, to_status, actor_type, actor_id, reason)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: CreateRescheduleRequest :one
INSERT INTO reschedule_requests (session_id, requested_by, reason, proposed_start)
VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetHomeVisit :one
SELECT * FROM home_visits WHERE session_id = $1;

-- name: GetRecordBrief :one
SELECT complaint, pain_before, pain_after, cardinality(treatments)::int AS treatment_count,
  (SELECT count(*) FROM session_body_areas a WHERE a.session_id = r.session_id)::int AS area_count,
  extra_points, injury_surcharge, deleted_at
FROM session_records r WHERE r.session_id = $1;

-- Pasien wajib lengkap sebelum "arrive" (§7.1): HP & tanggal lahir.
-- name: PatientComplete :one
SELECT (phone IS NOT NULL AND birth_date IS NOT NULL)::bool FROM patients WHERE id = $1;

-- name: CreateDraftInvoice :one
INSERT INTO invoices (branch_id, patient_id, session_id, kind, status, subtotal, total)
VALUES ($1, $2, $3, 'session', 'draft', $4, $4)
ON CONFLICT (session_id) DO NOTHING
RETURNING id;

-- name: InsertInvoiceItem :exec
INSERT INTO invoice_items (invoice_id, kind, service_id, description, qty, unit_price, amount, sort_order)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);
