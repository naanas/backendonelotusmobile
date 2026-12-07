-- Kolom Laravel yang belum punya tempat di skema Supabase (hanya menambah; fitur yang ada tidak berubah).
-- Dipakai juga oleh aplikasi Laravel yang kini membaca/menulis DB Supabase langsung.
--   patients.religion          ← data_pasiens.agama
--   pemeriksaan.legacy_id      ← perawatan.id (id Laravel; id Supabase bisa beda karena bentrok dengan id buatan aplikasi)
--   staff.remember_token       ← users.remember_token (fitur "ingat saya" Laravel)
-- Idempoten. Sudah diterapkan ke DB produksi 2026-12-07 (bersama sinkronisasi data dump 7 Des, lihat impor-laravel-2026-12-07/).
BEGIN;
ALTER TABLE public.patients ADD COLUMN IF NOT EXISTS religion text;
ALTER TABLE public.pemeriksaan ADD COLUMN IF NOT EXISTS legacy_id bigint;
CREATE UNIQUE INDEX IF NOT EXISTS pemeriksaan_legacy_id_key ON public.pemeriksaan (legacy_id);
ALTER TABLE public.staff ADD COLUMN IF NOT EXISTS remember_token varchar(100);
UPDATE public.pemeriksaan SET legacy_id = id WHERE legacy_id IS NULL AND created_by IS NULL AND id <= 8176;
-- Pengganti tabel `forms` MySQL: kiriman Google Form yang sudah ditambahkan jadi pasien di web Laravel.
-- Diisi dari dump 7 Des (1.248 baris; 1 baris pasiennya tidak ada di Supabase).
CREATE TABLE IF NOT EXISTS public.laravel_forms (
  id bigserial PRIMARY KEY,
  "timestamp" text,
  patient_id uuid NOT NULL REFERENCES public.patients (id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS laravel_forms_patient_id_idx ON public.laravel_forms (patient_id);
ALTER TABLE public.laravel_forms ENABLE ROW LEVEL SECURITY;
COMMIT;
