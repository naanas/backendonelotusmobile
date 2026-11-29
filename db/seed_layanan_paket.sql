-- ============================================================================
-- One Lotus — data LAYANAN & PAKET (jalankan di Supabase → SQL Editor).
-- Aman dijalankan berulang (tidak menggandakan data).
-- Cabang: One Lotus Malang (5b9a6393-c3a9-4214-bcfe-8525c119ee46). Cabang lain: tambahkan barisnya
-- di bagian "cabang tempat layanan/paket tersedia" setelah cabangnya dibuat.
-- ============================================================================
BEGIN;

-- ----------------------------------------------------------------------------
-- 1. LAYANAN (harga satuan). Data asli dari database lama (backup 28 Nov 2026).
--    duration_min harus kelipatan 15. home_visit_allowed = bisa dipesan home visit.
-- ----------------------------------------------------------------------------
INSERT INTO public.services (id, name, duration_min, price, home_visit_allowed, is_active) VALUES
  ('1ad27f20-7ecb-49d1-a146-9d3204c3e22e', 'Adjustment Therapy',     60, 250000, true, true),
  ('5dc38d6b-eb10-4afd-bd06-bc73e640611e', 'Akupuntur',              60, 150000, true, true),
  ('88bcdee4-146d-4eeb-acf2-c4324ebc7529', 'Masase Cedera Berat',    60, 300000, true, true),
  ('da17f6e7-1c8a-4db6-8f01-d1bea499be6f', 'Masase Cedera Ringan',   60, 150000, true, true),
  ('48b26fc3-d200-402b-9d61-f38062fac2f1', 'Sport Massage 45 menit', 45, 125000, true, true),
  ('af5aaeea-6fe2-4e81-8d52-7a35b0bb8ee1', 'Sport Massage 60 menit', 60, 150000, true, true),
  ('3ce5dbef-be1f-4244-a43a-892b21a8ba01', 'Sport Massage 90 menit', 90, 200000, true, true)
ON CONFLICT (id) DO UPDATE SET name = excluded.name, duration_min = excluded.duration_min, price = excluded.price,
  home_visit_allowed = excluded.home_visit_allowed, is_active = excluded.is_active;

-- Cabang tempat layanan tersedia (semua layanan di One Lotus Malang).
INSERT INTO public.service_branches (service_id, branch_id)
SELECT s.id, '5b9a6393-c3a9-4214-bcfe-8525c119ee46'::uuid FROM public.services s
ON CONFLICT DO NOTHING;

-- Ruang terapi (dipakai penjadwalan; data asli dari database lama).
INSERT INTO public.rooms (id, branch_id, name, capacity, is_active) VALUES
  ('a7bd5924-83e0-4068-b558-ae8669c8a818', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'Ruang Terapi 1', 4, true)
ON CONFLICT (id) DO NOTHING;

-- ----------------------------------------------------------------------------
-- 2. PAKET SESI. Belum ada data paket resmi → ISI DAFTAR DI BAWAH, lalu hapus tanda komentar (--).
--    nama          : nama paket yang tampil di aplikasi pasien
--    sesi          : jumlah sesi (kuota) dalam paket, minimal 1
--    berlaku_hari  : masa berlaku sejak dibeli/lunas, minimal 1 hari
--    harga         : harga paket (Rupiah, tanpa titik)
--    layanan       : nama layanan PERSIS seperti di bagian 1 (paket hanya bisa dipakai untuk layanan ini)
--    Aplikasi menampilkan "hemat RpX" = harga satuan layanan × sesi − harga paket.
-- ----------------------------------------------------------------------------
WITH paket (nama, sesi, berlaku_hari, harga, layanan) AS (
  VALUES
    (NULL::text, NULL::int, NULL::int, NULL::bigint, NULL::text)  -- baris kosong (abaikan), jangan dihapus
  --, ('Paket 5x Adjustment Therapy', 5, 90, 0, 'Adjustment Therapy')       -- contoh format; ganti harga
  --, ('Paket 4x Sport Massage 60 menit', 4, 60, 0, 'Sport Massage 60 menit')
),
isi AS (SELECT * FROM paket WHERE nama IS NOT NULL),
baru AS (
  INSERT INTO public.packages (name, session_count, valid_days, price, is_active)
  SELECT i.nama, i.sesi, i.berlaku_hari, i.harga, true FROM isi i
  WHERE NOT EXISTS (SELECT 1 FROM public.packages p WHERE p.name = i.nama)
  RETURNING id, name
),
layanan_paket AS (
  INSERT INTO public.package_services (package_id, service_id)
  SELECT b.id, s.id FROM baru b JOIN isi i ON i.nama = b.name JOIN public.services s ON s.name = i.layanan
  ON CONFLICT DO NOTHING
  RETURNING package_id
)
-- Cabang tempat paket bisa dibeli (paket tanpa cabang TIDAK tampil di aplikasi).
INSERT INTO public.package_branches (package_id, branch_id)
SELECT b.id, '5b9a6393-c3a9-4214-bcfe-8525c119ee46'::uuid FROM baru b
ON CONFLICT DO NOTHING;

-- Paket yang nama layanannya salah ketik (tidak tertaut ke layanan apa pun) → batalkan semuanya.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM public.packages p WHERE NOT EXISTS (SELECT 1 FROM public.package_services x WHERE x.package_id = p.id)) THEN
    RAISE EXCEPTION 'Ada paket tanpa layanan — cek ejaan kolom "layanan" (harus sama persis dengan nama layanan).';
  END IF;
END $$;

COMMIT;

-- Cek hasil:
-- SELECT p.name, p.session_count, p.valid_days, p.price, array_agg(DISTINCT s.name) AS layanan
-- FROM public.packages p JOIN public.package_services x ON x.package_id = p.id JOIN public.services s ON s.id = x.service_id
-- GROUP BY p.id ORDER BY p.name;
