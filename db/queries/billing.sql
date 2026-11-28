-- ---- Tagihan ----
-- name: GetInvoice :one
SELECT * FROM invoices WHERE id = $1;

-- name: GetInvoiceForUpdate :one
SELECT * FROM invoices WHERE id = $1 FOR UPDATE;

-- name: GetInvoiceBySession :one
SELECT * FROM invoices WHERE session_id = $1;

-- name: ListInvoiceItems :many
SELECT * FROM invoice_items WHERE invoice_id = $1 ORDER BY sort_order, id;

-- name: AddInvoiceItem :exec
INSERT INTO invoice_items (invoice_id, kind, service_id, package_id, description, qty, unit_price, amount, sort_order)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: CreateInvoice :one
INSERT INTO invoices (id, branch_id, patient_id, session_id, kind, status) VALUES ($1, $2, $3, $4, $5, 'draft') RETURNING *;

-- name: SaveInvoiceTotals :one
UPDATE invoices SET subtotal = $2, member_discount = $3, voucher_id = $4, voucher_discount = $5, manual_discount = $6,
  manual_discount_reason = $7, manual_discount_status = $8, points_used = $9, points_discount = $10, total = $11
WHERE id = $1 RETURNING *;

-- name: IssueInvoice :one
UPDATE invoices SET status = 'unpaid', number = $2, issued_at = now(), issued_by = $3 WHERE id = $1 RETURNING *;

-- name: SetInvoiceStatus :one
UPDATE invoices SET status = $2 WHERE id = $1 RETURNING *;

-- name: AddInvoicePaid :one
UPDATE invoices SET paid_amount = paid_amount + sqlc.arg(amount)::bigint,
  status = CASE WHEN paid_amount + sqlc.arg(amount)::bigint >= total THEN 'paid'::invoice_status ELSE 'partially_paid'::invoice_status END,
  paid_at = CASE WHEN paid_amount + sqlc.arg(amount)::bigint >= total THEN now() ELSE paid_at END,
  business_date = coalesce(business_date, sqlc.arg(business_date)::date)
WHERE id = sqlc.arg(id) RETURNING *;

-- name: NextInvoiceSeq :one
SELECT (count(*) + 1)::int FROM invoices WHERE branch_id = $1 AND number LIKE sqlc.arg(prefix)::text || '%';

-- name: LockKey :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(key)::text, 0));

-- name: ListInvoicePayments :many
SELECT y.*, s.name AS collector_name FROM payments y LEFT JOIN staff s ON s.id = y.collected_by
WHERE y.invoice_id = $1 ORDER BY y.created_at;

-- name: GetPayment :one
SELECT y.*, s.name AS collector_name FROM payments y LEFT JOIN staff s ON s.id = y.collected_by WHERE y.id = $1;

-- name: GetPaymentForUpdate :one
SELECT * FROM payments WHERE id = $1 FOR UPDATE;

-- name: GetPaymentByGatewayRef :one
SELECT * FROM payments WHERE gateway = $1 AND gateway_ref = $2 FOR UPDATE;

-- name: PendingPaymentExists :one
SELECT EXISTS (SELECT 1 FROM payments WHERE invoice_id = $1 AND status IN ('pending', 'awaiting_verification'))::bool;

-- name: CreatePayment :one
INSERT INTO payments (id, invoice_id, method, amount, status, cash_received, change_given, package_ownership_id, points_used,
  gateway, gateway_ref, gateway_payload, qr_string, va_bank, va_number, payment_url, expires_at, bank_name, proof_attachment_id,
  collected_by, collected_at_location, paid_at, offline_created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
RETURNING *;

-- name: SetPaymentStatus :one
UPDATE payments SET status = $2, paid_at = CASE WHEN $2 = 'succeeded'::payment_status THEN coalesce(paid_at, now()) ELSE paid_at END,
  reject_reason = coalesce(sqlc.narg(reason), reject_reason),
  verified_by = coalesce(sqlc.narg(verified_by), verified_by),
  verified_at = CASE WHEN sqlc.narg(verified_by)::uuid IS NOT NULL THEN now() ELSE verified_at END
WHERE id = $1 RETURNING *;

-- name: SetPaymentGateway :one
UPDATE payments SET gateway_ref = $2, gateway_payload = $3, qr_string = $4, va_number = $5, payment_url = $6, expires_at = $7
WHERE id = $1 RETURNING *;

-- name: ExpiredGatewayPayments :many
SELECT id FROM payments WHERE status = 'pending' AND gateway IS NOT NULL AND expires_at < now() LIMIT 100;

-- name: StalePendingPayments :many
SELECT id, gateway_ref FROM payments WHERE status = 'pending' AND gateway IS NOT NULL AND gateway_ref IS NOT NULL
  AND created_at < now() - interval '2 minutes' AND (expires_at IS NULL OR expires_at > now()) LIMIT 50;

-- ---- Paket & poin ----
-- name: GetOwnershipForUpdate :one
SELECT * FROM package_ownerships WHERE id = $1 FOR UPDATE;

-- name: UseOwnership :one
UPDATE package_ownerships SET sessions_used = sessions_used + 1,
  status = CASE WHEN sessions_used + 1 >= sessions_total THEN 'exhausted'::ownership_status ELSE status END
WHERE id = $1 RETURNING *;

-- name: InsertPackageUsage :exec
INSERT INTO package_usages (package_ownership_id, session_id, payment_id) VALUES ($1, $2, $3);

-- name: CreateOwnership :one
INSERT INTO package_ownerships (patient_id, package_id, branch_id, invoice_id, sessions_total, starts_on, expires_on, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending_payment') RETURNING *;

-- name: ActivateOwnershipsForInvoice :exec
UPDATE package_ownerships SET status = 'active' WHERE invoice_id = $1 AND status = 'pending_payment';

-- name: ActiveMember :one
SELECT EXISTS (SELECT 1 FROM package_ownerships WHERE patient_id = $1 AND status = 'active')::bool;

-- ---- Struk ----
-- name: NextReceiptNumber :one
INSERT INTO receipt_counters (branch_id, last_value) VALUES ($1, 1)
ON CONFLICT (branch_id) DO UPDATE SET last_value = receipt_counters.last_value + 1
RETURNING last_value;

-- name: CreateReceipt :one
INSERT INTO receipts (invoice_id, branch_id, number, snapshot) VALUES ($1, $2, $3, $4) RETURNING *;

-- name: GetReceipt :one
SELECT * FROM receipts WHERE id = $1;

-- name: GetReceiptByInvoice :one
SELECT * FROM receipts WHERE invoice_id = $1 ORDER BY issued_at DESC LIMIT 1;

-- name: SetReceiptPDF :exec
UPDATE receipts SET pdf_path = $2 WHERE id = $1;
