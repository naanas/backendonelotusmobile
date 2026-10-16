-- Data awal: area tubuh (kode = slug peta tubuh), konfigurasi bawaan, bucket penyimpanan.
set search_path = app, public;

insert into app.body_areas (code, name, sort_order) values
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
on conflict (code) do update set name = excluded.name;

-- Nilai bawaan; angka bertanda workshop (§16) wajib dikonfirmasi mitra.
insert into app.app_config (key, value) values
  ('min_app_version', '{"staff":"1.0.0","patient":"1.0.0"}'::jsonb),
  ('maintenance', '{"active":false,"message":null,"until":null}'::jsonb),
  ('discount_approval_threshold', '{"percent":20,"amount":100000}'::jsonb),
  ('refund_approval_threshold', '{"amount":200000}'::jsonb),
  ('allow_partial_payment', 'false'::jsonb),
  ('points_rules', '{"earn_per_rupiah":10000,"point_value":100,"max_redeem_percent":50,"expiry_days":365}'::jsonb),
  ('booking_rules', '{"max_active_per_patient":3,"auto_accept":false,"reschedule_deadline":"18:00 H-1","dp_required":false,"dp_timeout_min":30}'::jsonb),
  ('qris_expiry_min', '15'::jsonb),
  ('late_threshold_min', '15'::jsonb),
  ('session_edit_window_hours', '24'::jsonb),
  ('notification_retention_days', '90'::jsonb),
  ('policy_version', '"2026-10"'::jsonb)
on conflict (key) do nothing;

-- Bucket privat Supabase Storage (hanya API Go yang membuat signed URL).
do $$
begin
  if exists (select 1 from information_schema.tables where table_schema = 'storage' and table_name = 'buckets') then
    insert into storage.buckets (id, name, public, file_size_limit) values
      ('clinical',   'clinical',   false, 10485760),   -- rontgen, foto, catatan suara (10 MB)
      ('payments',   'payments',   false, 10485760),   -- bukti transfer
      ('exercises',  'exercises',  false, 52428800),   -- video latihan (50 MB)
      ('documents',  'documents',  false, 20971520),   -- struk PDF, ekspor laporan
      ('intake',     'intake',     false, 10485760)    -- foto rontgen dari form WB-01
    on conflict (id) do nothing;
  end if;
end $$;
