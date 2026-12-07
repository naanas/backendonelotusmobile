-- Cabang: One Lotus Malang diganti One Lotus Turen (id sama → booking/sesi/tagihan/terapis lama ikut Turen),
-- ditambah One Lotus Batu & One Lotus Bali. Setelan, layanan & ruangan disalin dari Turen.
-- Terapis Turen juga dipasang di Batu; admin di semua cabang; Bali belum ada terapis.
-- Koordinat perkiraan dari alamat — koreksi bila perlu.
-- Catatan: backend masih memakai WIB untuk semua cabang (kolom timezone belum dibaca), jadi Bali juga Asia/Jakarta.
-- Idempoten. Sudah diterapkan ke DB produksi 2026-12-07.

BEGIN;

UPDATE public.branches SET code = 'TRN', name = 'One Lotus Turen',
  address = 'Jl. Stadion Utara, Turen, Kec. Turen, Kabupaten Malang, Jawa Timur 65175',
  lat = -8.1695, lng = 112.6958
WHERE id = '5b9a6393-c3a9-4214-bcfe-8525c119ee46' AND code = 'MAL';

INSERT INTO public.branches (code, name, address, lat, lng, phone_wa, timezone, opening_hours, checkin_radius_m,
  transport_rate_per_km, home_visit_max_km, is_active)
SELECT v.code, v.name, v.address, v.lat, v.lng, b.phone_wa, 'Asia/Jakarta', b.opening_hours, b.checkin_radius_m,
  b.transport_rate_per_km, b.home_visit_max_km, true
FROM public.branches b, (VALUES
  ('BTU', 'One Lotus Batu', 'Jl. Hayam Wuruk Gg. II No.25, Oro-Oro Ombo, Kec. Batu, Kota Batu, Jawa Timur 65316', -7.8790, 112.5205),
  ('BAL', 'One Lotus Bali', 'Gg. Cipta Selaras No.41, Pemecutan Klod, Kec. Denpasar Bar., Kota Denpasar, Bali 80119', -8.6745, 115.2010)
) v(code, name, address, lat, lng)
WHERE b.code = 'TRN'
ON CONFLICT (code) DO NOTHING;

INSERT INTO public.service_branches (service_id, branch_id)
SELECT sb.service_id, nb.id FROM public.service_branches sb
JOIN public.branches t ON t.id = sb.branch_id AND t.code = 'TRN'
CROSS JOIN public.branches nb WHERE nb.code IN ('BTU', 'BAL')
ON CONFLICT DO NOTHING;

INSERT INTO public.rooms (branch_id, name, capacity, is_active)
SELECT nb.id, r.name, r.capacity, true FROM public.rooms r
JOIN public.branches t ON t.id = r.branch_id AND t.code = 'TRN'
CROSS JOIN public.branches nb WHERE nb.code IN ('BTU', 'BAL')
ON CONFLICT (branch_id, name) DO NOTHING;

INSERT INTO public.staff_roles (staff_id, branch_id, role)
SELECT sr.staff_id, nb.id, sr.role FROM public.staff_roles sr
JOIN public.branches t ON t.id = sr.branch_id AND t.code = 'TRN'
CROSS JOIN public.branches nb
WHERE (sr.role = 'therapist' AND nb.code = 'BTU') OR (sr.role = 'admin' AND nb.code IN ('BTU', 'BAL'))
ON CONFLICT DO NOTHING;

COMMIT;
