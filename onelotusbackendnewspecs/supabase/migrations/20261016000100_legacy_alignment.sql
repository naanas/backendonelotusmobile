-- =====================================================================
-- Penyesuaian skema terhadap data asli Laravel (dump u1581527_lotusdb, 16 Okt 2026)
-- Temuan: tanggal lahir tidak valid, nama 1 huruf, nomor pasien ganda,
-- satu nomor HP dipakai beberapa pasien (keluarga).
-- =====================================================================
set search_path = app, public;

-- 1. Data lama boleh belum lengkap; ditandai untuk dilengkapi front desk
alter table app.patients alter column birth_date drop not null;
alter table app.patients drop constraint if exists patients_birth_date_check;
alter table app.patients add constraint patients_birth_date_check
  check (birth_date is null or (birth_date <= current_date and birth_date >= date '1900-01-01'));
alter table app.patients drop constraint if exists patients_name_check;
alter table app.patients add constraint patients_name_check check (length(name) between 1 and 100);

alter table app.patients add column if not exists legacy_number bigint;           -- nomor asli di sistem lama
alter table app.patients add column if not exists data_issues text[] not null default '{}';
comment on column app.patients.data_issues is
  'Masalah data dari impor: birth_date_invalid, phone_invalid, phone_missing, duplicate_number, name_short, possible_duplicate. Dihapus saat diperbaiki front desk.';
create index if not exists patients_data_issues_idx on app.patients using gin (data_issues);

-- 2. Satu akun aplikasi pasien (satu nomor HP) bisa mengelola beberapa pasien (anak, orang tua)
alter table app.patient_accounts drop constraint if exists patient_accounts_patient_id_key;
comment on column app.patient_accounts.patient_id is 'Pasien utama (pemilik nomor). Anggota keluarga lain di patient_account_links.';
create table if not exists app.patient_account_links (
  account_id  uuid not null references app.patient_accounts(id) on delete cascade,
  patient_id  uuid not null references app.patients(id),
  relation    text not null default 'self' check (relation in ('self','child','parent','spouse','sibling','other')),
  linked_at   timestamptz not null default now(),
  primary key (account_id, patient_id)
);
alter table app.patient_account_links enable row level security;
grant select, insert, update, delete on app.patient_account_links to onelotus_api;
