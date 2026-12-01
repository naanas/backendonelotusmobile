-- ============================================================================
-- Index untuk query yang dipakai di jalur sering (invoice pasien, kwitansi, lonceng notifikasi, booking,
-- lampiran Formulir, worker push, webhook Dupay). Hanya menambah index & menghapus 2 index duplikat;
-- tidak mengubah data maupun perilaku. Aman dijalankan kapan saja (tabel masih kecil).
-- ============================================================================
BEGIN;

-- ListInvoiceItems / GetReceiptByInvoice (invoice pasien, kwitansi)
CREATE INDEX IF NOT EXISTS invoice_items_invoice_idx ON public.invoice_items (invoice_id, sort_order);
CREATE INDEX IF NOT EXISTS receipts_invoice_idx ON public.receipts (invoice_id, issued_at DESC);

-- Lonceng notifikasi (daftar & tandai dibaca per penerima)
CREATE INDEX IF NOT EXISTS notifications_recipient_idx
  ON public.notifications (recipient_type, recipient_id, created_at DESC) WHERE deleted_at IS NULL;

-- Booking per pasien & booking dari sesi (FormulirBookingOfSession saat pelunasan)
CREATE INDEX IF NOT EXISTS bookings_patient_idx ON public.bookings (patient_id, requested_start DESC);
CREATE INDEX IF NOT EXISTS bookings_session_idx ON public.bookings (session_id) WHERE session_id IS NOT NULL;

-- Lampiran per pemilik (hitung lampiran tiap baris menu Formulir, lampiran rekam medis)
CREATE INDEX IF NOT EXISTS attachments_owner_idx ON public.attachments (owner_type, owner_id);

-- Worker push/WA (ClaimOutbox: status antre & send_after)
CREATE INDEX IF NOT EXISTS message_outbox_claim_idx
  ON public.message_outbox (send_after) WHERE status IN ('queued', 'failed');

-- Alamat & paket pasien
CREATE INDEX IF NOT EXISTS patient_addresses_patient_idx ON public.patient_addresses (patient_id);
CREATE INDEX IF NOT EXISTS package_ownerships_patient_idx ON public.package_ownerships (patient_id, status);

-- Webhook Dupay: cari pembayaran dari order_id (gateway_ref = $1 OR gateway_payload->>'order_id' = $1)
CREATE INDEX IF NOT EXISTS payments_gateway_ref_idx ON public.payments (gateway_ref) WHERE gateway_ref IS NOT NULL;
CREATE INDEX IF NOT EXISTS payments_order_id_idx ON public.payments ((gateway_payload->>'order_id'));

-- Duplikat persis dari pemeriksaan_patient_idx / pemeriksaan_date_idx (sisa migrasi data Laravel)
DROP INDEX IF EXISTS public.legacy_records_patient_idx;
DROP INDEX IF EXISTS public.legacy_records_record_date_idx;

COMMIT;
