-- Data awal (cabang, layanan, akun demo) untuk database pengembangan. Jalankan setelah db/schema.sql.
-- Dipindah dari db/schema.sql lama; semua tabel kini di schema public.

-- ============================================================================

-- 1. Konfigurasi Global (app_config)
INSERT INTO public.app_config (key, value) VALUES
  ('min_app_version', '{"staff":"1.0.0","patient":"1.0.0"}'::jsonb),
  ('maintenance', '{"active":false,"message":null,"until":null}'::jsonb),
  ('discount_approval_threshold', '{"percent":20,"amount":100000}'::jsonb),
  ('refund_approval_threshold', '{"amount":200000}'::jsonb),
  ('allow_partial_payment', 'false'::jsonb),
  ('points_rules', '{"earn_per_rupiah":10000,"point_value":100,"max_redeem_percent":50,"expiry_days":365}'::jsonb),
  ('booking_rules', '{"max_active_per_patient":3,"auto_accept":true,"reschedule_deadline":"18:00 H-1","dp_required":false,"dp_timeout_min":30}'::jsonb),
  ('qris_expiry_min', '15'::jsonb),
  ('late_threshold_min', '15'::jsonb),
  ('session_edit_window_hours', '24'::jsonb),
  ('notification_retention_days', '90'::jsonb),
  ('policy_version', '"2026-10"'::jsonb)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value;

-- 2. Area Tubuh (body_areas)
INSERT INTO public.body_areas (code, name, sort_order) VALUES
  ('abs', 'Perut', 0),
  ('adductors', 'Paha dalam', 10),
  ('ankles', 'Pergelangan kaki', 20),
  ('biceps', 'Lengan atas depan (biseps)', 30),
  ('calves', 'Betis', 40),
  ('chest', 'Dada', 50),
  ('deltoids', 'Bahu', 60),
  ('feet', 'Telapak kaki', 70),
  ('forearm', 'Lengan bawah', 80),
  ('gluteal', 'Bokong', 90),
  ('hamstring', 'Paha belakang', 100),
  ('hands', 'Tangan', 110),
  ('head', 'Kepala', 120),
  ('knees', 'Lutut', 130),
  ('lower-back', 'Punggung bawah (lumbal)', 140),
  ('neck', 'Leher', 150),
  ('obliques', 'Perut samping', 160),
  ('quadriceps', 'Paha depan', 170),
  ('tibialis', 'Tulang kering', 180),
  ('trapezius', 'Trapezius (bahu–leher)', 190),
  ('triceps', 'Lengan atas belakang (triseps)', 200),
  ('upper-back', 'Punggung atas', 210)
ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name;

-- 3. Cabang Klinik (branches) & Ruangan (rooms)
INSERT INTO public.branches (id, code, name, address, lat, lng, timezone, opening_hours, checkin_radius_m, transport_rate_per_km, is_active) VALUES
  ('5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'TRN', 'One Lotus Turen', 'Jl. Stadion Utara, Turen, Kec. Turen, Kabupaten Malang, Jawa Timur 65175', -8.1695, 112.6958, 'Asia/Jakarta',
   '{"mon":[["08:00","20:00"]],"tue":[["08:00","20:00"]],"wed":[["08:00","20:00"]],"thu":[["08:00","20:00"]],"fri":[["08:00","20:00"]],"sat":[["08:00","20:00"]],"sun":[["09:00","17:00"]]}'::jsonb,
   200, 0, true)
ON CONFLICT (id) DO NOTHING;

INSERT INTO public.rooms (branch_id, name, capacity, is_active) VALUES
  ('5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'Ruang Terapi 1', 4, true)
ON CONFLICT (branch_id, name) DO NOTHING;

-- 4. Katalog Layanan (services) & Pemetaan Cabang (service_branches)
INSERT INTO public.services (id, name, duration_min, price, home_visit_allowed, is_active) VALUES
  ('1ad27f20-7ecb-49d1-a146-9d3204c3e22e', 'Adjustment Therapy', 60, 250000, false, true),
  ('5dc38d6b-eb10-4afd-bd06-bc73e640611e', 'Akupuntur', 60, 150000, false, true),
  ('88bcdee4-146d-4eeb-acf2-c4324ebc7529', 'Masase Cedera Berat', 60, 300000, false, true),
  ('da17f6e7-1c8a-4db6-8f01-d1bea499be6f', 'Masase Cedera Ringan', 60, 150000, false, true),
  ('48b26fc3-d200-402b-9d61-f38062fac2f1', 'Sport Massage 45 menit', 45, 125000, false, true),
  ('af5aaeea-6fe2-4e81-8d52-7a35b0bb8ee1', 'Sport Massage 60 menit', 60, 150000, false, true),
  ('3ce5dbef-be1f-4244-a43a-892b21a8ba01', 'Sport Massage 90 menit', 90, 200000, false, true)
ON CONFLICT (id) DO NOTHING;

INSERT INTO public.service_branches (service_id, branch_id) VALUES
  ('1ad27f20-7ecb-49d1-a146-9d3204c3e22e', '5b9a6393-c3a9-4214-bcfe-8525c119ee46'),
  ('5dc38d6b-eb10-4afd-bd06-bc73e640611e', '5b9a6393-c3a9-4214-bcfe-8525c119ee46'),
  ('88bcdee4-146d-4eeb-acf2-c4324ebc7529', '5b9a6393-c3a9-4214-bcfe-8525c119ee46'),
  ('da17f6e7-1c8a-4db6-8f01-d1bea499be6f', '5b9a6393-c3a9-4214-bcfe-8525c119ee46'),
  ('48b26fc3-d200-402b-9d61-f38062fac2f1', '5b9a6393-c3a9-4214-bcfe-8525c119ee46'),
  ('af5aaeea-6fe2-4e81-8d52-7a35b0bb8ee1', '5b9a6393-c3a9-4214-bcfe-8525c119ee46'),
  ('3ce5dbef-be1f-4244-a43a-892b21a8ba01', '5b9a6393-c3a9-4214-bcfe-8525c119ee46')
ON CONFLICT DO NOTHING;

-- 5. Akun Staf Demo (staff & staff_roles)
INSERT INTO public.staff (id, name, username, password_hash, must_change_password, status) VALUES
  ('42fbe96e-a601-457d-adf2-cc948160b219', 'Demo Owner', 'demo.owner', '$argon2id$v=19$m=65536,t=1,p=2$1IzYFtw7XdHk6yEUK5K+Dw$OF0T18Fhd41eLe0+tfI2j3gDk4epP0iG/5AI/nY1kls', false, 'active'),
  ('6ac1b8a0-0043-4c1b-b063-4f2c8a5382f7', 'Demo Kasir', 'demo.kasir', '$argon2id$v=19$m=65536,t=1,p=2$iTa46PfqLstpoZCzp3zTgw$9ciL+iEg72Vll8+j67egqrqehoHARuoVEY0uP3BTFFE', false, 'active'),
  ('849f5266-023e-413b-a081-e801433b3c7a', 'Demo Terapis', 'demo.terapis', '$argon2id$v=19$m=65536,t=1,p=2$0Lue3uHvPLuslf99NdtUwQ$ifhRFa7ebBj6naTea7N0WvXsiaqetnzWzqzeYngvvw8', false, 'active'),
  ('dc7967dd-dece-4d71-a67f-63d945e5b407', 'Demo Terapis Dua', 'demo.terapis2', '$2a$10$QmTs3/XWOz1VCaLFRoYcA.ICfvWmKjVDpoiEGCC04RSSa7LjvzUG2', false, 'active'),
  ('7c06d5d3-c6a3-415c-b7b5-9cf258fa1c0d', 'Demo Semua Peran', 'demo.semua', '$argon2id$v=19$m=65536,t=1,p=2$dU5WlUR26e44vc9scXVftQ$WAEIyM0QONV40q6eIoqtjG/T5bfkcncCMLg6lqJOdpM', false, 'active')
ON CONFLICT (id) DO NOTHING;

INSERT INTO public.staff_roles (staff_id, branch_id, role) VALUES
  ('42fbe96e-a601-457d-adf2-cc948160b219', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'owner'),
  ('6ac1b8a0-0043-4c1b-b063-4f2c8a5382f7', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'cashier'),
  ('849f5266-023e-413b-a081-e801433b3c7a', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'therapist'),
  ('dc7967dd-dece-4d71-a67f-63d945e5b407', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'therapist'),
  ('7c06d5d3-c6a3-415c-b7b5-9cf258fa1c0d', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'owner'),
  ('7c06d5d3-c6a3-415c-b7b5-9cf258fa1c0d', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'cashier'),
  ('7c06d5d3-c6a3-415c-b7b5-9cf258fa1c0d', '5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'therapist')
ON CONFLICT DO NOTHING;
