-- name: InsertHomeVisit :exec
INSERT INTO home_visits (session_id, distance_km, transport_fee) VALUES ($1, $2, $3)
ON CONFLICT (session_id) DO UPDATE SET distance_km = excluded.distance_km, transport_fee = excluded.transport_fee;

-- name: GetPatientAddress :one
SELECT * FROM patient_addresses WHERE id = $1 AND patient_id = $2;
