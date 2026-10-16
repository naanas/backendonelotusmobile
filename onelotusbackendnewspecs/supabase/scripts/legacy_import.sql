-- =====================================================================
-- Impor data Laravel (MySQL Hostinger) → skema baru. Jalankan SEKALI, manual.
-- Disesuaikan dengan dump asli u1581527_lotusdb (16 Okt 2026):
--   users + roles Spatie (model_has_roles), data_pasiens (+agama, ttl DATE),
--   perawatan TANPA kolom `bagian` & `tanggal`, forms (jejak Google Form).
--
-- Langkah:
--   1. python3 tools/load_mysql_dump.py dump.sql | psql "$DATABASE_URL"   (membuat schema `legacy`)
--   2. psql "$DATABASE_URL" -f supabase/scripts/legacy_import.sql
--   3. Cek laporan di akhir, lalu COMMIT (atau ROLLBACK bila angka tidak cocok).
--
-- Keputusan:
--   * `agama` TIDAK dipindah (tidak dipakai layanan; prinsip minimisasi data UU PDP).
--   * Nomor pasien ganda: pemilik pertama (id terkecil) mempertahankan nomor,
--     sisanya mendapat nomor baru; nomor asli tetap tersimpan di legacy_number.
--   * Data tidak valid tidak dibuang, tapi diberi tanda di patients.data_issues.
-- =====================================================================
begin;
set search_path = app, public;

-- 0. Cabang awal (sesuaikan alamat & koordinat)
insert into app.branches (code, name, address, lat, lng)
values ('PST', 'Klinik Pusat Malang', 'Jl. Soekarno-Hatta No. 9, Lowokwaru, Malang', -7.9425, 112.6230)
on conflict (code) do nothing;

-- 1. Staf: users + Spatie roles → staff + staff_roles
--    Hash bcrypt ($2y$) disimpan apa adanya; API Go rehash ke argon2id saat login berhasil.
insert into app.staff (legacy_user_id, name, username, password_hash, must_change_password, status, created_at)
select u.id, trim(u.name),
       lower(regexp_replace(u.username, '[^a-zA-Z0-9.]', '', 'g')),
       u.password, true, 'active', coalesce(u.created_at, now())
from legacy.users u
on conflict (legacy_user_id) do nothing;

insert into app.staff_roles (staff_id, branch_id, role)
select s.id, b.id,
       case when r.name = 'admin' then 'owner'::app.staff_role else 'therapist'::app.staff_role end
from legacy.model_has_roles mr
join legacy.roles r on r.id = mr.role_id
join app.staff s on s.legacy_user_id = mr.model_id
cross join (select id from app.branches where code = 'PST') b
where mr.model_type like '%User'
on conflict do nothing;
-- Catatan: peran 'user' lama dipetakan ke terapis. Akun kasir/front desk ubah manual setelah impor.

-- 2. Pasien
create temp table _p as
select p.*,
       row_number() over (partition by p.nomor order by p.id) as rn,
       regexp_replace(coalesce(p.tlp, ''), '\D', '', 'g') as tlp_digits,
       lower(regexp_replace(coalesce(p.gender, ''), '[^a-zA-Z]', '', 'g')) as g
from legacy.data_pasiens p;

-- nomor lama tertinggi dipakai sebagai titik awal nomor baru
select setval('app.patient_number_seq', greatest((select max(nomor) from legacy.data_pasiens), 1));

insert into app.patients (legacy_id, number, legacy_number, name, birth_date, birth_place, gender, phone, address,
                          height_cm, weight_kg, occupation, hobby, home_branch_id, data_issues, created_at, updated_at)
select p.id,
       case when p.rn = 1 then p.nomor::int else nextval('app.patient_number_seq')::int end,
       p.nomor,
       coalesce(nullif(initcap(trim(p.nama)), ''), '(tanpa nama)'),
       case when p.ttl between date '1900-01-01' and current_date then p.ttl end,
       nullif(nullif(trim(p.tempat_lahir), ''), '-'),
       case when p.g in ('p', 'perempuan', 'wanita', 'female') then 'female'::app.gender else 'male'::app.gender end,
       case when p.tlp_digits ~ '^0[0-9]{8,13}$'  then '+62' || substr(p.tlp_digits, 2)
            when p.tlp_digits ~ '^62[0-9]{8,13}$' then '+' || p.tlp_digits
            when p.tlp_digits ~ '^8[0-9]{8,12}$'  then '+62' || p.tlp_digits end,
       nullif(nullif(trim(p.alamat), ''), '-'),
       case when p.tb between 50 and 250 then p.tb end,
       case when p.bb between 2 and 300 then p.bb end,
       nullif(nullif(trim(p.instansi), ''), '-'),
       nullif(nullif(trim(p.hobi), ''), '-'),
       (select id from app.branches where code = 'PST'),
       array_remove(array[
         case when not (p.ttl between date '1900-01-01' and current_date) then 'birth_date_invalid' end,
         case when p.tlp_digits = '' then 'phone_missing'
              when not (p.tlp_digits ~ '^0[0-9]{8,13}$' or p.tlp_digits ~ '^62[0-9]{8,13}$' or p.tlp_digits ~ '^8[0-9]{8,12}$')
              then 'phone_invalid' end,
         case when p.rn > 1 then 'duplicate_number' end,
         case when length(trim(p.nama)) < 2 then 'name_short' end
       ], null),
       coalesce(p.created_at, now()), coalesce(p.updated_at, now())
from _p p
on conflict (legacy_id) do nothing;

-- kandidat data ganda: nama + tanggal lahir sama (nomor HP sama TIDAK ditandai: wajar untuk keluarga)
update app.patients a set data_issues = array_append(a.data_issues, 'possible_duplicate')
where a.legacy_id is not null and a.birth_date is not null
  and exists (select 1 from app.patients b
              where b.id <> a.id and lower(b.name) = lower(a.name) and b.birth_date = a.birth_date)
  and not ('possible_duplicate' = any(a.data_issues));

-- persetujuan data pasien lama: sumber 'legacy', diminta ulang saat pasien pertama kali masuk aplikasi
insert into app.consents (patient_id, policy_version, health_data, reminders, promo, source)
select id, 'legacy', true, false, false, 'legacy' from app.patients where legacy_id is not null;

-- 3. Pemeriksaan lama → legacy_records (baca-saja di "Catatan lama")
--    Dump asli tidak punya kolom `bagian` maupun `tanggal`: area dibiarkan kosong, tanggal = created_at.
insert into app.legacy_records (id, patient_id, record_date, complaint, cause, injury_duration, analysis,
                                treatment, area, calming_area, conclusion, therapist_name, xray_url)
select r.id, p.id, r.created_at::date,
       nullif(trim(r.keluhan), ''), nullif(trim(r.penyebab), ''),
       nullif(nullif(trim(r.lama_cedera), ''), '-'),
       nullif(trim(r.analisa), ''), nullif(trim(r.treatment), ''),
       null, nullif(trim(r.bagian_penenang), ''), nullif(trim(r.kesimpulan), ''),
       nullif(trim(r.terapis), ''),
       case when r.hasil_rontgen ~ '^https?://' then r.hasil_rontgen end
from legacy.perawatan r
join app.patients p on p.legacy_id = r.data_pasien_id
on conflict (id) do nothing;

-- 4. Laporan rekonsiliasi
select 'staff' as item, (select count(*) from legacy.users)::text as lama,
       (select count(*) from app.staff where legacy_user_id is not null)::text as baru
union all select 'staff tanpa peran', '', (select count(*) from app.staff s where legacy_user_id is not null
                                            and not exists (select 1 from app.staff_roles r where r.staff_id = s.id))::text
union all select 'patients', (select count(*) from legacy.data_pasiens)::text, (select count(*) from app.patients where legacy_id is not null)::text
union all select 'records', (select count(*) from legacy.perawatan)::text, (select count(*) from app.legacy_records)::text
union all select 'records yatim (tidak diimpor)', (select count(*) from legacy.perawatan r
                                                    where not exists (select 1 from legacy.data_pasiens p where p.id = r.data_pasien_id))::text, ''
union all select 'forms (tidak diimpor)', (select count(*) from legacy.forms)::text, ''
union all select 'issue: ' || i, '', count(*)::text
          from app.patients, unnest(data_issues) i where legacy_id is not null group by i;

-- commit;   -- jalankan setelah angka di atas dicek
