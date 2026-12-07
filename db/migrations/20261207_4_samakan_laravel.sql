-- Supabase disamakan persis dengan MySQL Laravel (keputusan user 2026-12-07).
-- 1. Data yang hanya dibuat lewat aplikasi (pasien tanpa legacy_id + booking/sesi/tagihan/pemeriksaannya) dihapus.
-- 2. Nomor pasien boleh ganda: data Laravel punya 31 nomor yang dipakai 67 pasien. Nomor baru tetap max+1
--    (dikunci pg_advisory_xact_lock(7001)); edit pasien tanpa mengubah nomor tidak dicek bentrok.
-- 3. Nomor pasien = nomor Laravel (12 pasien 7 Des kembali ke 6105–6116; 36 pasien nomor ganda kembali ke nomor aslinya).
-- 4. pemeriksaan.therapist_name kembali ke teks asli Laravel; tautan akun staf tetap di pemeriksaan_terapis.
-- Sudah diterapkan ke DB produksi 2026-12-07. Cadangan sebelum perubahan: skema backup_20261207b.
BEGIN;
DELETE FROM public.patients WHERE legacy_id IS NULL;
ALTER TABLE public.patients DROP CONSTRAINT IF EXISTS patients_number_key;
CREATE INDEX IF NOT EXISTS patients_number_idx ON public.patients (number);
-- (UPDATE nomor per pasien dijalankan sekali dari dump; lihat impor-laravel-2026-12-07/README.md)
UPDATE public.pemeriksaan SET therapist_name = therapist_name_asli
WHERE therapist_name_asli IS NOT NULL AND therapist_name IS DISTINCT FROM therapist_name_asli;
COMMIT;
