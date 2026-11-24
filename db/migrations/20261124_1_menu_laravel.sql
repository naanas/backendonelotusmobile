-- ============================================================================
-- Tahap 1 — menu staf versi Laravel (admin & terapis) di atas tabel aplikasi.
-- AMAN dijalankan saat backend lama masih live: backend lama tetap bisa membaca `legacy_records`
-- lewat view kompatibilitas. Tahap 2 (20261124_2_nomor_pasien.sql) dijalankan SETELAH backend baru di-deploy.
-- ============================================================================
BEGIN;

-- 1. Tabel Laravel lama. Semua datanya sudah ada di tabel aplikasi:
--    data_pasiens → patients (legacy_id), perawatan → pemeriksaan, users → staff (legacy_user_id).
--    Tidak dipakai kode mana pun lagi. registration_forms (sys) kosong & tidak dipakai.
DROP TABLE IF EXISTS
  public.model_has_roles, public.personal_access_tokens, public.forms, public.form_pendaftaran,
  public.perawatan, public.data_pasiens, public.roles, public.users, sys.registration_forms
  CASCADE;

-- 2. Pemeriksaan (dulu perawatan Laravel / sys.legacy_records): satu tabel untuk data lama & baru.
ALTER TABLE sys.legacy_records SET SCHEMA public;
ALTER TABLE public.legacy_records RENAME TO pemeriksaan;
ALTER TABLE public.pemeriksaan RENAME COLUMN imported_at TO created_at;
ALTER TABLE public.pemeriksaan RENAME CONSTRAINT legacy_records_pkey TO pemeriksaan_pkey;
ALTER TABLE public.pemeriksaan RENAME CONSTRAINT legacy_records_patient_id_fkey TO pemeriksaan_patient_id_fkey;
ALTER TABLE public.pemeriksaan RENAME CONSTRAINT legacy_records_created_by_fkey TO pemeriksaan_created_by_fkey;
ALTER TABLE public.pemeriksaan
  ADD COLUMN IF NOT EXISTS booking_id uuid REFERENCES public.bookings(id) ON DELETE SET NULL;
CREATE SEQUENCE IF NOT EXISTS public.pemeriksaan_id_seq OWNED BY public.pemeriksaan.id;
SELECT setval('public.pemeriksaan_id_seq', coalesce((SELECT max(id) FROM public.pemeriksaan), 0) + 1, false);
ALTER TABLE public.pemeriksaan ALTER COLUMN id SET DEFAULT nextval('public.pemeriksaan_id_seq');
CREATE INDEX IF NOT EXISTS pemeriksaan_patient_idx ON public.pemeriksaan (patient_id, record_date DESC);
CREATE INDEX IF NOT EXISTS pemeriksaan_date_idx ON public.pemeriksaan (record_date);
ALTER TABLE public.pemeriksaan ENABLE ROW LEVEL SECURITY;

-- View kompatibilitas untuk backend lama (dihapus di tahap 2).
CREATE VIEW sys.legacy_records AS
  SELECT id, patient_id, record_date, complaint, cause, injury_duration, analysis, treatment, area, calming_area,
         conclusion, therapist_name, xray_url, created_at AS imported_at
  FROM public.pemeriksaan;

-- 3. Formulir: isian keluhan form web + tanda sudah disetujui terapis/admin.
ALTER TABLE public.bookings
  ADD COLUMN IF NOT EXISTS intake      jsonb,
  ADD COLUMN IF NOT EXISTS approved_at timestamptz,
  ADD COLUMN IF NOT EXISTS approved_by uuid REFERENCES public.staff(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS bookings_formulir_idx ON public.bookings (created_at DESC) WHERE approved_at IS NULL;

COMMIT;
