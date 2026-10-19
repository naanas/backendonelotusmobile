-- ---- Tagihan ----
-- name: GetInvoice :one
SELECT * FROM invoices WHERE id = $1;

-- name: GetInvoiceForUpdate :one
SELECT * FROM invoices WHERE id = $1 FOR UPDATE;

-- name: GetInvoiceBySession :one
SELECT * FROM invoices WHERE session_id = $1;

-- name: ListInvoiceItems :many
SELECT * FROM invoice_items WHERE invoice_id = $1 ORDER BY sort_order, id;

-- name: DeleteInvoiceItems :exec
DELETE FROM invoice_items WHERE invoice_id = $1;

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

-- name: AddInvoiceRefunded :one
UPDATE invoices SET refunded_amount = refunded_amount + sqlc.arg(amount)::bigint,
  status = CASE WHEN refunded_amount + sqlc.arg(amount)::bigint >= paid_amount THEN 'refunded'::invoice_status
                ELSE 'partially_refunded'::invoice_status END
WHERE id = sqlc.arg(id) RETURNING *;

-- name: CancelInvoice :one
UPDATE invoices SET status = 'cancelled', cancelled_at = now(), cancel_reason = $2 WHERE id = $1 RETURNING *;

-- Nomor tagihan INV-{kode}-{yyMM}-{5 digit}: urutan per cabang per bulan (dipanggil di bawah advisory lock).
-- name: NextInvoiceSeq :one
SELECT (count(*) + 1)::int FROM invoices WHERE branch_id = $1 AND number LIKE sqlc.arg(prefix)::text || '%';

-- name: LockKey :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(key)::text, 0));

-- name: ListInvoices :many
SELECT i.*, p.number AS patient_number, p.name AS patient_name, p.birth_date AS patient_birth_date, p.gender AS patient_gender,
       p.phone AS patient_phone, p.is_archived AS patient_archived
FROM invoices i JOIN patients p ON p.id = i.patient_id
LEFT JOIN sessions s ON s.id = i.session_id
WHERE i.branch_id = sqlc.arg(branch_id)
  AND (sqlc.narg(statuses)::text[] IS NULL OR i.status::text = ANY (sqlc.narg(statuses)::text[]))
  AND (sqlc.narg(day_start)::timestamptz IS NULL OR (i.created_at >= sqlc.narg(day_start)::timestamptz AND i.created_at < sqlc.narg(day_end)::timestamptz))
  AND (sqlc.narg(method)::text IS NULL OR EXISTS (SELECT 1 FROM payments y WHERE y.invoice_id = i.id AND y.method::text = sqlc.narg(method)::text AND y.status = 'succeeded'))
  AND (sqlc.narg(collected_by)::uuid IS NULL OR EXISTS (SELECT 1 FROM payments y WHERE y.invoice_id = i.id AND y.collected_by = sqlc.narg(collected_by)::uuid))
  AND (sqlc.narg(q)::text IS NULL OR i.number ILIKE '%' || sqlc.narg(q)::text || '%' OR p.name ILIKE '%' || sqlc.narg(q)::text || '%')
  AND (sqlc.narg(home_visit_of)::uuid IS NULL OR (s.therapist_id = sqlc.narg(home_visit_of)::uuid AND s.location_type = 'home_visit'))
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (i.created_at, i.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY i.created_at DESC, i.id DESC
LIMIT sqlc.arg(lim);

-- ---- Pembayaran ----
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

-- name: ListPaymentsForVerify :many
SELECT y.*, s.name AS collector_name FROM payments y
JOIN invoices i ON i.id = y.invoice_id LEFT JOIN staff s ON s.id = y.collected_by
WHERE i.branch_id = sqlc.arg(branch_id)
  AND (sqlc.narg(status)::text IS NULL OR y.status::text = sqlc.narg(status)::text)
  AND (sqlc.narg(method)::text IS NULL OR y.method::text = sqlc.narg(method)::text)
ORDER BY y.created_at DESC LIMIT 200;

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

-- name: ReturnOwnershipSession :one
UPDATE package_ownerships SET sessions_used = greatest(sessions_used - 1, 0),
  status = CASE WHEN status = 'exhausted' THEN 'active'::ownership_status ELSE status END
WHERE id = $1 RETURNING *;

-- name: InsertPackageUsage :exec
INSERT INTO package_usages (package_ownership_id, session_id, payment_id) VALUES ($1, $2, $3);

-- name: ReverseUsageForPayment :one
UPDATE package_usages SET reversed_at = now() WHERE payment_id = $1 AND reversed_at IS NULL RETURNING package_ownership_id;

-- name: CreateOwnership :one
INSERT INTO package_ownerships (patient_id, package_id, branch_id, invoice_id, sessions_total, starts_on, expires_on, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'pending_payment') RETURNING *;

-- name: ActivateOwnershipsForInvoice :exec
UPDATE package_ownerships SET status = 'active' WHERE invoice_id = $1 AND status = 'pending_payment';

-- name: RefundOwnershipsForInvoice :exec
UPDATE package_ownerships SET status = 'refunded' WHERE invoice_id = $1;

-- name: InsertPoints :exec
INSERT INTO points_ledger (patient_id, delta, reason, invoice_id, payment_id, expires_at, note) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: PointsEarnedOnInvoice :one
SELECT coalesce(sum(delta), 0)::int FROM points_ledger WHERE invoice_id = $1 AND reason IN ('earn', 'refund_reversal');

-- name: PointsHistory :many
SELECT delta, reason, expires_at, created_at FROM points_ledger WHERE patient_id = $1 ORDER BY created_at DESC LIMIT 50;

-- name: ExpiringPoints :many
SELECT delta, expires_at FROM points_ledger WHERE patient_id = $1 AND delta > 0 AND expires_at > now()
  AND expires_at < now() + interval '30 days' ORDER BY expires_at;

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

-- name: MarkReceiptSent :exec
UPDATE receipts SET last_sent_at = now() WHERE id = $1;

-- ---- Refund ----
-- name: CreateRefund :one
INSERT INTO refunds (invoice_id, payment_id, kind, amount, reason_code, note, method, proof_attachment_id, impact, status, requested_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING *;

-- name: GetRefundForUpdate :one
SELECT * FROM refunds WHERE id = $1 FOR UPDATE;

-- name: SetRefundStatus :one
UPDATE refunds SET status = $2, impact = coalesce(sqlc.narg(impact), impact), approval_id = coalesce(sqlc.narg(approval_id), approval_id),
  processed_by = CASE WHEN $2 = 'processed'::refund_status THEN sqlc.narg(processed_by) ELSE processed_by END,
  processed_at = CASE WHEN $2 = 'processed'::refund_status THEN now() ELSE processed_at END
WHERE id = $1 RETURNING *;

-- name: ListRefunds :many
SELECT r.* FROM refunds r JOIN invoices i ON i.id = r.invoice_id
WHERE i.branch_id = sqlc.arg(branch_id)
  AND (sqlc.narg(status)::text IS NULL OR r.status::text = sqlc.narg(status)::text)
  AND (sqlc.narg(from_at)::timestamptz IS NULL OR r.created_at >= sqlc.narg(from_at)::timestamptz)
  AND (sqlc.narg(to_at)::timestamptz IS NULL OR r.created_at < sqlc.narg(to_at)::timestamptz)
ORDER BY r.created_at DESC LIMIT 200;

-- name: SessionCommissions :many
SELECT * FROM commissions WHERE invoice_id = $1 OR session_id = sqlc.narg(session_id)::uuid;

-- name: InsertCommission :exec
INSERT INTO commissions (staff_id, session_id, invoice_id, refund_id, period, amount, basis) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- ---- Piutang ----
-- name: ListReceivables :many
SELECT i.id, i.balance, i.issued_at, i.created_at, p.id AS patient_id, p.number AS patient_number, p.name AS patient_name,
       p.birth_date AS patient_birth_date, p.gender AS patient_gender, p.phone AS patient_phone,
       coalesce((SELECT max(o.created_at) FROM message_outbox o WHERE o.related_type = 'invoice' AND o.related_id = i.id), 'epoch')::timestamptz AS last_reminded_at
FROM invoices i JOIN patients p ON p.id = i.patient_id
WHERE i.branch_id = sqlc.arg(branch_id) AND i.status IN ('unpaid', 'awaiting_payment', 'partially_paid') AND i.balance > 0
  AND coalesce(i.issued_at, i.created_at) <= now() - make_interval(days => sqlc.arg(min_age_days)::int)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (i.created_at, i.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY i.created_at DESC, i.id DESC
LIMIT sqlc.arg(lim);

-- name: RecentlyMessaged :one
SELECT EXISTS (SELECT 1 FROM message_outbox WHERE recipient = $1 AND template_key = $2 AND created_at > now() - interval '7 days')::bool;

-- ---- Kas ----
-- name: CashClosingExists :one
SELECT EXISTS (SELECT 1 FROM cash_closings WHERE branch_id = $1 AND business_date = $2)::bool;

-- name: StaffNameOf :one
SELECT name FROM staff WHERE id = $1;

-- name: InsertVoucherRedemption :exec
INSERT INTO voucher_redemptions (voucher_id, invoice_id, patient_id, amount) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: VoucherCode :one
SELECT code::text FROM vouchers WHERE id = $1;
