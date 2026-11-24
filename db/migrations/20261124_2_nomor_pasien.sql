-- ============================================================================
-- Tahap 2 — jalankan SETELAH backend branch `laravel-admin-terapis` di-deploy (backend lama akan error
-- membaca pasien tanpa nomor).
-- Nomor pasien tidak lagi otomatis: pasien dari form web / aplikasi pasien mendapat nomor saat kirimannya
-- disetujui terapis/admin di menu Formulir (Laravel: max(nomor) + 1). Staf yang menambah pasien langsung
-- tetap mendapat nomor saat itu juga.
-- ============================================================================
BEGIN;

DROP VIEW IF EXISTS sys.legacy_records;

ALTER TABLE public.patients ALTER COLUMN number DROP DEFAULT, ALTER COLUMN number DROP NOT NULL;
DROP SEQUENCE IF EXISTS public.patient_number_seq;

-- Pasien yang dibuat sendiri lewat form web / aplikasi (bukan data Laravel, bukan ditambah staf) belum pernah
-- disetujui → nomornya dicabut supaya muncul di Formulir.
UPDATE public.patients SET number = NULL WHERE legacy_id IS NULL AND created_by IS NULL;

-- Kiriman lama dari pasien yang sudah bernomor dianggap sudah disetujui (tidak menumpuk di Formulir).
UPDATE public.bookings b SET approved_at = coalesce(b.responded_at, b.created_at)
FROM public.patients p
WHERE p.id = b.patient_id AND p.number IS NOT NULL AND b.approved_at IS NULL;

COMMIT;
