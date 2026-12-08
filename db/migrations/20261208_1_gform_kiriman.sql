-- Arsip kiriman Google Form lama (sheet "form1" yang dulu dibaca halaman Formulir Laravel lewat opensheet).
-- Diisi/diperbarui dengan `php artisan gform:impor` (upsert per Timestamp). Status "sudah ditambahkan" = ada baris
-- laravel_forms dengan timestamp sama & nama pasien sama (logika cekForm lama).
-- Sudah diterapkan ke DB produksi 2026-12-08.
CREATE TABLE IF NOT EXISTS public.gform_kiriman (
  id bigserial PRIMARY KEY,
  "timestamp" text NOT NULL UNIQUE,          -- teks asli sheet, mis. "07/12/2026 9:57:41"
  dikirim timestamptz,                       -- Timestamp sebagai waktu WIB
  nama text NOT NULL,
  data jsonb NOT NULL,                       -- satu baris sheet apa adanya (kolom = judul pertanyaan)
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS gform_kiriman_dikirim_idx ON public.gform_kiriman (dikirim DESC);
CREATE INDEX IF NOT EXISTS laravel_forms_timestamp_idx ON public.laravel_forms ("timestamp");
ALTER TABLE public.gform_kiriman ENABLE ROW LEVEL SECURITY;
