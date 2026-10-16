-- =====================================================================
-- One Lotus — skema database inti (Supabase / PostgreSQL 15+)
-- Semua tabel ada di schema `app` yang TIDAK diekspos PostgREST.
-- Aplikasi (Flutter staf & pasien, web intake) hanya bicara ke API Go;
-- API Go terhubung langsung ke Postgres (role `onelotus_api`).
-- Uang: BIGINT rupiah (tanpa desimal). Waktu: timestamptz (UTC), tampil WIB.
-- ID: uuid (boleh dibuat klien untuk tulis offline — idempoten).
-- =====================================================================

create extension if not exists pgcrypto;
create extension if not exists citext;
create extension if not exists pg_trgm;
create extension if not exists pg_trgm;

create schema if not exists app;
set search_path = app, public;

-- ---------------------------------------------------------------------
-- ENUM
-- ---------------------------------------------------------------------
create type app.staff_role        as enum ('owner','admin','therapist','cashier');
create type app.record_status     as enum ('active','inactive');
create type app.gender            as enum ('male','female');
create type app.location_type     as enum ('clinic','home_visit');
create type app.session_status    as enum ('pending_confirmation','scheduled','arrived','in_progress','completed','cancelled','no_show');
create type app.booking_status    as enum ('pending','accepted','proposed','rejected','expired','cancelled');
create type app.booking_source    as enum ('patient_app','website','staff');
create type app.injury_cause      as enum ('sport','fall','work','accident','other');
create type app.duration_unit     as enum ('day','week','month','year');
create type app.body_mode         as enum ('treated','calming');
create type app.body_side         as enum ('l','r','c');
create type app.attachment_kind   as enum ('xray','photo','voice','document','video','transfer_proof');
create type app.attachment_owner  as enum ('session','patient','intake','payment','home_visit','exercise','refund');
create type app.upload_status     as enum ('pending','uploaded','failed');
create type app.invoice_kind      as enum ('session','package','booking_dp','manual');
create type app.invoice_status    as enum ('draft','unpaid','awaiting_payment','partially_paid','paid','cancelled','partially_refunded','refunded');
create type app.item_kind         as enum ('service','extra_point','injury_surcharge','transport','package','adjustment');
create type app.payment_method    as enum ('cash','qris','va','transfer_manual','package','points','payment_link','ewallet');
create type app.payment_status    as enum ('pending','succeeded','failed','expired','awaiting_verification','rejected','cancelled');
create type app.payment_gateway   as enum ('tripay');
create type app.collect_location  as enum ('clinic','home_visit','online');
create type app.refund_status     as enum ('requested','approved','rejected','processed');
create type app.refund_kind       as enum ('full','partial');
create type app.ownership_status  as enum ('pending_payment','active','exhausted','expired','refunded');
create type app.points_reason     as enum ('earn','redeem','redeem_reversal','refund_reversal','expire','referral','adjust');
create type app.discount_type     as enum ('percent','amount');
create type app.commission_scope  as enum ('service','home_visit','extra_point');
create type app.commission_status as enum ('estimated','approved','paid');
create type app.handover_status   as enum ('carried','handed_over','received','received_with_diff');
create type app.approval_type     as enum ('leave','refund','manual_discount','commission','password_reset','cash_difference','exercise_proposal','transfer_verification');
create type app.approval_status   as enum ('pending','approved','rejected');
create type app.leave_status      as enum ('pending','approved','rejected','cancelled');
create type app.template_kind     as enum ('treatment','analysis_quick','conclusion_quick','equipment_checklist','wa_message');
create type app.channel           as enum ('whatsapp','push','sms','email');
create type app.outbox_status     as enum ('queued','sending','sent','failed','cancelled');
create type app.subject_type      as enum ('staff','patient','system','public');
create type app.intake_status     as enum ('new','processed','merged','rejected');
create type app.program_status    as enum ('active','ended','cancelled');
create type app.settle_status     as enum ('matched','mismatch','unsettled','checked');
create type app.export_status     as enum ('queued','processing','ready','failed');
create type app.deletion_status   as enum ('requested','processing','done','rejected');

-- ---------------------------------------------------------------------
-- UTIL: updated_at + version (optimistic concurrency untuk sinkron offline)
-- ---------------------------------------------------------------------
create or replace function app.touch_row() returns trigger language plpgsql as $$
begin
  new.updated_at := now();
  if tg_op = 'UPDATE' then
    new.version := old.version + 1;
  end if;
  return new;
end $$;

-- ---------------------------------------------------------------------
-- KONFIGURASI & ORGANISASI
-- ---------------------------------------------------------------------
create table app.app_config (
  key         text primary key,               -- mis. 'min_app_version', 'maintenance', 'discount_approval_threshold'
  value       jsonb not null,
  updated_at  timestamptz not null default now(),
  updated_by  uuid
);

create table app.branches (
  id                     uuid primary key default gen_random_uuid(),
  code                   text not null unique check (code ~ '^[A-Z]{2,5}$'),   -- 'PST' → nomor struk STR-PST-02841
  name                   text not null,
  address                text not null,
  lat                    double precision not null,
  lng                    double precision not null,
  phone_wa               text,
  timezone               text not null default 'Asia/Jakarta',
  opening_hours          jsonb not null default '{}'::jsonb,                 -- {"mon":[["08:00","20:00"]],...}
  checkin_radius_m       int  not null default 200 check (checkin_radius_m between 50 and 1000),
  transport_rate_per_km  bigint not null default 0 check (transport_rate_per_km >= 0),
  home_visit_max_km      numeric(6,2),
  intake_token           text not null default encode(gen_random_bytes(12),'hex'),  -- QR WB-01, bisa diganti
  is_active              boolean not null default true,
  created_at             timestamptz not null default now(),
  updated_at             timestamptz not null default now(),
  version                int not null default 1
);

create table app.rooms (
  id          uuid primary key default gen_random_uuid(),
  branch_id   uuid not null references app.branches(id),
  name        text not null,
  capacity    int not null default 1 check (capacity >= 1),
  is_active   boolean not null default true,
  unique (branch_id, name)
);

-- ---------------------------------------------------------------------
-- STAF & AUTENTIKASI
-- ---------------------------------------------------------------------
create table app.staff (
  id                    uuid primary key default gen_random_uuid(),
  legacy_user_id        bigint unique,                         -- users.id sistem Laravel lama
  name                  text not null check (length(name) between 2 and 100),
  username              citext not null unique check (username ~ '^[a-z0-9.]{4,30}$'),
  password_hash         text not null,                         -- argon2id
  must_change_password  boolean not null default true,
  phone                 text,
  photo_path            text,
  status                app.record_status not null default 'active',
  failed_login_count    int not null default 0,
  locked_until          timestamptz,
  password_changed_at   timestamptz,
  last_login_at         timestamptz,
  created_at            timestamptz not null default now(),
  updated_at            timestamptz not null default now(),
  version               int not null default 1
);

create table app.staff_roles (
  staff_id   uuid not null references app.staff(id) on delete cascade,
  branch_id  uuid not null references app.branches(id),
  role       app.staff_role not null,
  primary key (staff_id, branch_id, role)
);

create table app.auth_sessions (                                   -- refresh token per perangkat
  id                  uuid primary key default gen_random_uuid(),
  subject_type        app.subject_type not null check (subject_type in ('staff','patient')),
  subject_id          uuid not null,
  refresh_token_hash  text not null unique,
  device_id           text not null,
  device_name         text,
  platform            text check (platform in ('android','ios','web')),
  app_version         text,
  push_token          text,
  created_at          timestamptz not null default now(),
  last_used_at        timestamptz not null default now(),
  expires_at          timestamptz not null,
  revoked_at          timestamptz
);
create index on app.auth_sessions (subject_type, subject_id) where revoked_at is null;

create table app.otp_codes (
  id           uuid primary key default gen_random_uuid(),
  phone        text not null,
  purpose      text not null check (purpose in ('patient_login','change_phone','delete_account')),
  code_hash    text not null,
  attempts     int not null default 0,
  expires_at   timestamptz not null,
  consumed_at  timestamptz,
  created_at   timestamptz not null default now()
);
create index on app.otp_codes (phone, created_at desc);

-- ---------------------------------------------------------------------
-- PASIEN
-- ---------------------------------------------------------------------
create sequence app.patient_number_seq start 1;

create table app.patients (
  id                 uuid primary key default gen_random_uuid(),
  number             int not null unique default nextval('app.patient_number_seq'),  -- tampil "#0412"
  legacy_id          bigint unique,                     -- data_pasiens.id lama
  name               text not null check (length(name) between 2 and 100),
  birth_date         date not null check (birth_date <= current_date and birth_date > current_date - interval '120 years'),
  birth_place        text,
  gender             app.gender not null,
  phone              text check (phone ~ '^\+62[0-9]{8,13}$'),       -- dinormalisasi ke +62…
  phone_last4        text generated always as (right(phone, 4)) stored,
  address            text,
  address_lat        double precision,
  address_lng        double precision,
  emergency_contact  jsonb,                                -- {"name":..,"phone":..,"relation":..}
  height_cm          smallint check (height_cm between 50 and 250),
  weight_kg          numeric(5,1) check (weight_kg between 2 and 300),
  occupation         text,                                 -- "instansi" lama
  hobby              text,
  referral_source    text,
  referral_code      text unique,
  home_branch_id     uuid references app.branches(id),
  medical_alert      text,                                 -- banner peringatan medis (mis. "LBP kronis, hindari tekanan kuat L4–L5")
  promo_opt_in       boolean not null default false,
  is_archived        boolean not null default false,
  archived_at        timestamptz,
  archived_by        uuid references app.staff(id),
  merged_into_id     uuid references app.patients(id),
  created_by         uuid references app.staff(id),
  created_at         timestamptz not null default now(),
  updated_at         timestamptz not null default now(),
  version            int not null default 1
);
create index patients_name_trgm_idx on app.patients using gin (name gin_trgm_ops);
create index on app.patients (phone);
create index on app.patients (birth_date, lower(name));

create table app.patient_addresses (
  id          uuid primary key default gen_random_uuid(),
  patient_id  uuid not null references app.patients(id) on delete cascade,
  label       text not null default 'Rumah',
  address     text not null,
  lat         double precision not null,
  lng         double precision not null,
  landmark    text,
  is_default  boolean not null default false,
  created_at  timestamptz not null default now()
);

create table app.patient_accounts (                         -- akun Aplikasi Pasien (login OTP)
  id                     uuid primary key default gen_random_uuid(),
  phone                  text not null unique check (phone ~ '^\+62[0-9]{8,13}$'),
  patient_id             uuid unique references app.patients(id),
  link_failed_attempts   int not null default 0,
  created_at             timestamptz not null default now(),
  last_login_at          timestamptz,
  deleted_at             timestamptz
);

create table app.consents (
  id              uuid primary key default gen_random_uuid(),
  patient_id      uuid not null references app.patients(id),
  policy_version  text not null,
  health_data     boolean not null,
  reminders       boolean not null,
  promo           boolean not null default false,
  source          text not null check (source in ('intake_web','patient_app','staff_form','legacy')),
  accepted_at     timestamptz not null default now(),
  ip              inet,
  user_agent      text
);
create index on app.consents (patient_id, accepted_at desc);

create table app.injuries (                                 -- "cedera aktif" per pasien
  id              uuid primary key default gen_random_uuid(),
  patient_id      uuid not null references app.patients(id),
  title           text not null,                            -- mis. "Ankle kiri · inversion sprain"
  cause           app.injury_cause,
  cause_note      text,
  duration_value  smallint check (duration_value > 0),
  duration_unit   app.duration_unit,
  first_seen_on   date not null default current_date,
  resolved_on     date,
  created_at      timestamptz not null default now()
);
create index on app.injuries (patient_id) where resolved_on is null;

create table app.intake_submissions (                       -- WB-01 form via QR
  id             uuid primary key default gen_random_uuid(),
  branch_id      uuid not null references app.branches(id),
  queue_number   text not null,                             -- "A-07", reset harian per cabang
  payload        jsonb not null,                            -- isian mentah (nama, ttl, keluhan, dll.)
  status         app.intake_status not null default 'new',
  patient_id     uuid references app.patients(id),
  processed_by   uuid references app.staff(id),
  processed_at   timestamptz,
  submitted_at   timestamptz not null default now(),
  ip             inet
);
create index on app.intake_submissions (branch_id, status, submitted_at desc);

-- ---------------------------------------------------------------------
-- KATALOG: layanan, paket, area tubuh, template, latihan
-- ---------------------------------------------------------------------
create table app.services (
  id                   uuid primary key default gen_random_uuid(),
  name                 text not null,
  category             text,
  duration_min         int not null check (duration_min > 0 and duration_min % 15 = 0),
  price                bigint not null check (price >= 0),
  price_per_extra_point bigint not null default 0 check (price_per_extra_point >= 0),
  injury_surcharge     bigint not null default 0 check (injury_surcharge >= 0),
  member_price         bigint check (member_price >= 0),
  home_visit_allowed   boolean not null default false,
  is_active            boolean not null default true,
  created_at           timestamptz not null default now(),
  updated_at           timestamptz not null default now(),
  version              int not null default 1
);

create table app.service_branches (
  service_id  uuid not null references app.services(id) on delete cascade,
  branch_id   uuid not null references app.branches(id) on delete cascade,
  primary key (service_id, branch_id)
);

create table app.service_price_history (                    -- harga dikunci saat sesi, riwayat disimpan
  id                     uuid primary key default gen_random_uuid(),
  service_id             uuid not null references app.services(id),
  price                  bigint not null,
  price_per_extra_point  bigint not null,
  injury_surcharge       bigint not null,
  member_price           bigint,
  effective_from         timestamptz not null default now(),
  changed_by             uuid references app.staff(id)
);

create table app.packages (
  id             uuid primary key default gen_random_uuid(),
  name           text not null,
  session_count  int not null check (session_count >= 1),
  valid_days     int not null check (valid_days >= 1),
  price          bigint not null check (price >= 0),
  is_active      boolean not null default true,
  created_at     timestamptz not null default now(),
  updated_at     timestamptz not null default now(),
  version        int not null default 1
);
create table app.package_services (
  package_id  uuid not null references app.packages(id) on delete cascade,
  service_id  uuid not null references app.services(id),
  primary key (package_id, service_id)
);
create table app.package_branches (
  package_id  uuid not null references app.packages(id) on delete cascade,
  branch_id   uuid not null references app.branches(id),
  primary key (package_id, branch_id)
);

create table app.body_areas (                               -- kode peta tubuh (slug react-native-body-highlighter + sisi)
  code        text primary key,                             -- 'lower-back', 'deltoids', ...
  name        text not null,                                -- 'Punggung bawah (lumbal)'
  sort_order  int not null default 0,
  is_active   boolean not null default true
);

create table app.templates (
  id          uuid primary key default gen_random_uuid(),
  kind        app.template_kind not null,
  service_id  uuid references app.services(id),
  key         text not null,                                -- mis. 'reminder_h1', 'treatment.adjustment'
  title       text not null,
  content     jsonb not null,                               -- chip/teks/checklist; untuk WA: {"body":"Halo {nama}…","gateway_template":"..."}
  is_active   boolean not null default true,
  updated_at  timestamptz not null default now(),
  unique (kind, key, service_id)
);

create table app.exercises (
  id                    uuid primary key default gen_random_uuid(),
  name                  text not null,
  body_area_codes       text[] not null default '{}',
  level                 text check (level in ('easy','medium','hard')),
  video_path            text,
  video_url             text,
  steps                 jsonb not null default '[]'::jsonb,
  default_sets          smallint,
  default_reps          smallint,
  default_duration_sec  int,
  warnings              text,
  status                text not null default 'approved' check (status in ('proposed','approved','rejected','archived')),
  proposed_by           uuid references app.staff(id),
  created_at            timestamptz not null default now()
);

-- ---------------------------------------------------------------------
-- JADWAL, BOOKING, SESI
-- ---------------------------------------------------------------------
create table app.availability_blocks (                      -- jam tidak tersedia terapis (TR-02)
  id          uuid primary key default gen_random_uuid(),
  staff_id    uuid not null references app.staff(id),
  branch_id   uuid not null references app.branches(id),
  starts_at   timestamptz not null,
  ends_at     timestamptz not null check (ends_at > starts_at),
  rrule       text,                                         -- iCal RRULE untuk blok berulang
  reason      text,
  created_at  timestamptz not null default now()
);
create index on app.availability_blocks (staff_id, starts_at);

create table app.leave_requests (
  id           uuid primary key default gen_random_uuid(),
  staff_id     uuid not null references app.staff(id),
  starts_at    timestamptz not null,
  ends_at      timestamptz not null check (ends_at > starts_at),
  all_day      boolean not null default true,
  reason_code  text not null,
  note         text,
  status       app.leave_status not null default 'pending',
  approval_id  uuid,
  created_at   timestamptz not null default now()
);

create table app.bookings (
  id                  uuid primary key default gen_random_uuid(),
  source              app.booking_source not null,
  branch_id           uuid not null references app.branches(id),
  patient_id          uuid references app.patients(id),
  guest               jsonb,                                -- booking website tanpa akun: {"name","phone"}
  service_id          uuid not null references app.services(id),
  location_type       app.location_type not null default 'clinic',
  address             jsonb,                                -- snapshot alamat home visit
  preferred_staff_id  uuid references app.staff(id),
  requested_start     timestamptz not null,
  proposed_start      timestamptz,
  note                text,
  status              app.booking_status not null default 'pending',
  reject_reason       text,
  dp_invoice_id       uuid,
  session_id          uuid,
  responded_by        uuid references app.staff(id),
  responded_at        timestamptz,
  created_at          timestamptz not null default now(),
  check (patient_id is not null or guest is not null)
);
create index on app.bookings (branch_id, status, requested_start);

create table app.sessions (
  id                    uuid primary key default gen_random_uuid(),
  branch_id             uuid not null references app.branches(id),
  patient_id            uuid not null references app.patients(id),
  service_id            uuid not null references app.services(id),
  therapist_id          uuid references app.staff(id),
  room_id               uuid references app.rooms(id),
  location_type         app.location_type not null default 'clinic',
  address               jsonb,                              -- snapshot alamat untuk home visit
  scheduled_start       timestamptz not null,
  scheduled_end         timestamptz not null check (scheduled_end > scheduled_start),
  status                app.session_status not null default 'scheduled',
  status_reason         text,
  is_walk_in            boolean not null default false,
  booking_id            uuid references app.bookings(id),
  rescheduled_from_id   uuid references app.sessions(id),
  needs_action          boolean not null default false,      -- KS-08 sesi tanpa pengganti
  arrived_at            timestamptz,
  started_at            timestamptz,
  ended_at              timestamptz,
  price_snapshot        jsonb,                               -- harga layanan saat sesi dibuat (§KS-09)
  created_by            uuid references app.staff(id),
  created_at            timestamptz not null default now(),
  updated_at            timestamptz not null default now(),
  version               int not null default 1
);
create index on app.sessions (branch_id, scheduled_start);
create index on app.sessions (therapist_id, scheduled_start);
create index on app.sessions (patient_id, scheduled_start desc);
-- satu terapis hanya boleh punya 1 sesi berjalan
create unique index sessions_one_running_per_therapist on app.sessions (therapist_id) where status = 'in_progress';
alter table app.bookings add constraint bookings_session_fk foreign key (session_id) references app.sessions(id);

create table app.session_status_events (
  id          bigint generated always as identity primary key,
  session_id  uuid not null references app.sessions(id),
  from_status app.session_status,
  to_status   app.session_status not null,
  actor_type  app.subject_type not null,
  actor_id    uuid,
  reason      text,
  at          timestamptz not null default now()
);
create index on app.session_status_events (session_id, at);

create table app.reschedule_requests (                      -- terapis minta pindah jadwal (TR-01)
  id            uuid primary key default gen_random_uuid(),
  session_id    uuid not null references app.sessions(id),
  requested_by  uuid not null references app.staff(id),
  reason        text not null,
  proposed_start timestamptz,
  status        text not null default 'pending' check (status in ('pending','done','rejected')),
  created_at    timestamptz not null default now()
);

create table app.home_visits (
  session_id            uuid primary key references app.sessions(id),
  checkin_at            timestamptz,
  checkin_lat           double precision,
  checkin_lng           double precision,
  checkin_accuracy_m    real,
  checkin_distance_m    real,
  checkin_manual_reason text,                              -- di luar radius / GPS tidak akurat
  checkout_at           timestamptz,
  distance_km           numeric(6,2),                      -- cabang → alamat (untuk ongkos transport)
  transport_fee         bigint not null default 0,
  cancelled_on_site     boolean not null default false,
  cancel_reason         text,
  checklist             jsonb not null default '[]'::jsonb  -- [{"item":"Lampu infrared","checked":true}]
);

-- ---------------------------------------------------------------------
-- REKAM SESI (klinis)
-- ---------------------------------------------------------------------
create table app.session_records (
  session_id              uuid primary key references app.sessions(id),
  complaint               text not null,
  injury_id               uuid references app.injuries(id),
  cause                   app.injury_cause,
  cause_note              text,
  injury_duration_value   smallint,
  injury_duration_unit    app.duration_unit,
  analysis                text,                               -- INTERNAL: tidak pernah dikirim ke pasien
  conclusion              text,
  pain_before             smallint check (pain_before between 0 and 10),
  pain_after              smallint check (pain_after between 0 and 10),
  treatments              text[] not null default '{}',       -- kode chip treatment
  treatment_note          text,
  extra_points            smallint not null default 0 check (extra_points >= 0),   -- item tagihan tambahan
  injury_surcharge        boolean not null default false,
  summary_sent_at         timestamptz,
  created_by              uuid not null references app.staff(id),
  created_at              timestamptz not null default now(),
  updated_at              timestamptz not null default now(),
  version                 int not null default 1,
  deleted_at              timestamptz,
  deleted_by              uuid references app.staff(id)
);

create table app.session_body_areas (
  session_id  uuid not null references app.session_records(session_id) on delete cascade,
  area_code   text not null references app.body_areas(code),
  side        app.body_side not null,
  mode        app.body_mode not null,
  primary key (session_id, area_code, side, mode)
);

create table app.session_record_revisions (                 -- riwayat edit, addendum, salinan konflik
  id          bigint generated always as identity primary key,
  session_id  uuid not null references app.session_records(session_id),
  kind        text not null check (kind in ('edit','addendum','conflict_copy','delete')),
  version     int,
  snapshot    jsonb,                                         -- isi record sebelum perubahan / isi addendum
  actor_id    uuid not null references app.staff(id),
  device_id   text,
  at          timestamptz not null default now()
);

create table app.legacy_records (                           -- tabel `perawatan` lama, baca-saja ("Catatan lama")
  id              bigint primary key,                        -- perawatan.id lama
  patient_id      uuid not null references app.patients(id),
  record_date     date,
  complaint       text,
  cause           text,
  injury_duration text,
  analysis        text,
  treatment       text,
  area            text,
  calming_area    text,
  conclusion      text,
  therapist_name  text,
  xray_url        text,
  imported_at     timestamptz not null default now()
);

create table app.attachments (
  id            uuid primary key default gen_random_uuid(),
  owner_type    app.attachment_owner not null,
  owner_id      uuid not null,
  kind          app.attachment_kind not null,
  storage_path  text not null unique,                       -- bucket/obyek Supabase Storage (privat)
  mime          text not null,
  size_bytes    bigint not null check (size_bytes > 0),
  duration_sec  int,
  status        app.upload_status not null default 'pending',
  uploaded_by_type app.subject_type not null,
  uploaded_by   uuid,
  created_at    timestamptz not null default now(),
  uploaded_at   timestamptz
);
create index on app.attachments (owner_type, owner_id);

create table app.exercise_programs (
  id          uuid primary key default gen_random_uuid(),
  patient_id  uuid not null references app.patients(id),
  session_id  uuid references app.sessions(id),
  staff_id    uuid not null references app.staff(id),
  starts_on   date not null,
  ends_on     date not null check (ends_on >= starts_on),
  note        text,
  status      app.program_status not null default 'active',
  sent_at     timestamptz,
  created_at  timestamptz not null default now()
);
create table app.exercise_program_items (
  id            uuid primary key default gen_random_uuid(),
  program_id    uuid not null references app.exercise_programs(id) on delete cascade,
  exercise_id   uuid not null references app.exercises(id),
  sets          smallint,
  reps          smallint,
  duration_sec  int,
  per_day       smallint not null default 1 check (per_day between 1 and 10),
  sort_order    int not null default 0
);
create table app.exercise_logs (
  id               uuid primary key default gen_random_uuid(),
  program_item_id  uuid not null references app.exercise_program_items(id),
  log_date         date not null,
  done             boolean not null default true,
  note             text check (length(note) <= 300),
  pain_flag        boolean not null default false,          -- kata kunci nyeri berat → ditandai di TR-05
  created_at       timestamptz not null default now(),
  unique (program_item_id, log_date)
);

-- ---------------------------------------------------------------------
-- TAGIHAN & PEMBAYARAN
-- ---------------------------------------------------------------------
create table app.vouchers (
  id                 uuid primary key default gen_random_uuid(),
  code               citext not null unique check (code ~ '^[A-Z0-9]{3,20}$'),
  type               app.discount_type not null,
  value              bigint not null check (value > 0),
  min_amount         bigint not null default 0,
  service_ids        uuid[],
  branch_ids         uuid[],
  starts_at          timestamptz not null,
  ends_at            timestamptz not null check (ends_at > starts_at),
  quota_total        int,
  quota_per_patient  int,
  is_active          boolean not null default true,
  created_at         timestamptz not null default now(),
  check (type <> 'percent' or value <= 100)
);

create table app.invoices (
  id                       uuid primary key default gen_random_uuid(),
  number                   text unique,                      -- diisi saat terbit: INV-PST-2610-00123
  branch_id                uuid not null references app.branches(id),
  patient_id               uuid not null references app.patients(id),
  session_id               uuid unique references app.sessions(id),
  kind                     app.invoice_kind not null,
  status                   app.invoice_status not null default 'draft',
  subtotal                 bigint not null default 0 check (subtotal >= 0),
  member_discount          bigint not null default 0 check (member_discount >= 0),
  voucher_id               uuid references app.vouchers(id),
  voucher_discount         bigint not null default 0 check (voucher_discount >= 0),
  manual_discount          bigint not null default 0 check (manual_discount >= 0),
  manual_discount_reason   text,
  manual_discount_status   text check (manual_discount_status in ('none','pending_approval','approved','rejected')) default 'none',
  points_used              int not null default 0 check (points_used >= 0),
  points_discount          bigint not null default 0 check (points_discount >= 0),
  total                    bigint not null default 0 check (total >= 0),
  paid_amount              bigint not null default 0 check (paid_amount >= 0),
  refunded_amount          bigint not null default 0 check (refunded_amount >= 0),
  balance                  bigint generated always as (greatest(total - paid_amount, 0)) stored,
  issued_at                timestamptz,
  issued_by                uuid references app.staff(id),
  paid_at                  timestamptz,
  cancelled_at             timestamptz,
  cancel_reason            text,
  business_date            date,                              -- tanggal kas (untuk tutup kas)
  created_at               timestamptz not null default now(),
  updated_at               timestamptz not null default now(),
  version                  int not null default 1,
  check (status <> 'cancelled' or cancel_reason is not null)
);
create index on app.invoices (branch_id, status, created_at desc);
create index on app.invoices (patient_id, created_at desc);
alter table app.bookings add constraint bookings_dp_invoice_fk foreign key (dp_invoice_id) references app.invoices(id);

create table app.invoice_items (
  id           uuid primary key default gen_random_uuid(),
  invoice_id   uuid not null references app.invoices(id) on delete cascade,
  kind         app.item_kind not null,
  service_id   uuid references app.services(id),
  package_id   uuid references app.packages(id),
  description  text not null,
  qty          int not null default 1 check (qty >= 1),
  unit_price   bigint not null,
  amount       bigint not null,
  sort_order   int not null default 0,
  check (amount = qty * unit_price)
);

create table app.package_ownerships (
  id              uuid primary key default gen_random_uuid(),
  patient_id      uuid not null references app.patients(id),
  package_id      uuid not null references app.packages(id),
  branch_id       uuid not null references app.branches(id),
  invoice_id      uuid references app.invoices(id),
  sessions_total  int not null check (sessions_total >= 1),
  sessions_used   int not null default 0 check (sessions_used >= 0),
  starts_on       date not null,
  expires_on      date not null check (expires_on >= starts_on),
  status          app.ownership_status not null default 'pending_payment',
  created_at      timestamptz not null default now(),
  check (sessions_used <= sessions_total)
);
create index on app.package_ownerships (patient_id, status);

create table app.payments (
  id                    uuid primary key default gen_random_uuid(),   -- boleh dari klien (tunai offline)
  invoice_id            uuid not null references app.invoices(id),
  method                app.payment_method not null,
  amount                bigint not null check (amount > 0),
  status                app.payment_status not null default 'pending',
  -- tunai
  cash_received         bigint,
  change_given          bigint,
  -- paket & poin
  package_ownership_id  uuid references app.package_ownerships(id),
  points_used           int,
  -- gateway
  gateway               app.payment_gateway,
  gateway_ref           text,
  gateway_payload       jsonb,
  qr_string             text,
  va_bank               text,
  va_number             text,
  payment_url           text,
  expires_at            timestamptz,
  -- transfer manual
  bank_name             text,
  proof_attachment_id   uuid references app.attachments(id),
  verified_by           uuid references app.staff(id),
  verified_at           timestamptz,
  reject_reason         text,
  -- umum
  collected_by          uuid references app.staff(id),
  collected_at_location app.collect_location not null default 'clinic',
  paid_at               timestamptz,
  offline_created_at    timestamptz,                         -- tunai yang dicatat saat offline
  created_at            timestamptz not null default now(),
  updated_at            timestamptz not null default now(),
  unique (gateway, gateway_ref)
);
create index on app.payments (invoice_id);
create index on app.payments (status, expires_at) where status in ('pending','awaiting_verification');
-- cegah "tagih ganda": hanya satu pembayaran gateway yang sedang menunggu per tagihan
create unique index payments_one_pending_gateway on app.payments (invoice_id) where status = 'pending' and method in ('qris','va','payment_link','ewallet');

create table app.package_usages (
  id                    uuid primary key default gen_random_uuid(),
  package_ownership_id  uuid not null references app.package_ownerships(id),
  session_id            uuid references app.sessions(id),
  payment_id            uuid references app.payments(id),
  used_at               timestamptz not null default now(),
  reversed_at           timestamptz
);

create table app.points_ledger (
  id          bigint generated always as identity primary key,
  patient_id  uuid not null references app.patients(id),
  delta       int not null check (delta <> 0),
  reason      app.points_reason not null,
  invoice_id  uuid references app.invoices(id),
  payment_id  uuid references app.payments(id),
  expires_at  timestamptz,
  note        text,
  created_at  timestamptz not null default now()
);
create index on app.points_ledger (patient_id, created_at desc);

create table app.voucher_redemptions (
  voucher_id  uuid not null references app.vouchers(id),
  invoice_id  uuid not null references app.invoices(id),
  patient_id  uuid not null references app.patients(id),
  amount      bigint not null,
  redeemed_at timestamptz not null default now(),
  primary key (voucher_id, invoice_id)
);

create table app.receipt_counters (                         -- nomor struk berurutan per cabang
  branch_id   uuid primary key references app.branches(id),
  last_value  int not null default 0
);
create table app.receipts (
  id          uuid primary key default gen_random_uuid(),
  invoice_id  uuid not null references app.invoices(id),
  branch_id   uuid not null references app.branches(id),
  number      text not null unique,                         -- STR-PST-02841
  issued_at   timestamptz not null default now(),
  snapshot    jsonb not null,                               -- isi struk §6.4.5 saat terbit (tanpa catatan medis)
  pdf_path    text,
  last_sent_at timestamptz
);

create table app.refunds (
  id                   uuid primary key default gen_random_uuid(),
  invoice_id           uuid not null references app.invoices(id),
  payment_id           uuid references app.payments(id),
  kind                 app.refund_kind not null,
  amount               bigint not null check (amount > 0),
  reason_code          text not null,
  note                 text,
  method               text not null check (method in ('gateway','cash','transfer_manual','package_quota','points')),
  proof_attachment_id  uuid references app.attachments(id),
  impact               jsonb,                               -- {"package_sessions":1,"points":45,"commission":-25000}
  status               app.refund_status not null default 'requested',
  approval_id          uuid,
  requested_by         uuid not null references app.staff(id),
  processed_by         uuid references app.staff(id),
  processed_at         timestamptz,
  gateway_ref          text,
  created_at           timestamptz not null default now()
);

create table app.cash_handovers (                           -- kas tunai terapis home visit (TR-11 / KS-16)
  id               uuid primary key default gen_random_uuid(),
  therapist_id     uuid not null references app.staff(id),
  branch_id        uuid not null references app.branches(id),
  business_date    date not null,
  amount_expected  bigint not null check (amount_expected >= 0),
  amount_received  bigint,
  payment_ids      uuid[] not null default '{}',
  status           app.handover_status not null default 'carried',
  cashier_id       uuid references app.staff(id),
  note             text,
  handed_at        timestamptz,
  received_at      timestamptz,
  created_at       timestamptz not null default now(),
  check (status <> 'received_with_diff' or note is not null)
);

create table app.cash_closings (                            -- tutup kas harian (KS-17)
  id             uuid primary key default gen_random_uuid(),
  branch_id      uuid not null references app.branches(id),
  business_date  date not null,
  expected       jsonb not null,                            -- {"cash":..,"qris":..,"va":..,"transfer_manual":..}
  counted_cash   bigint not null check (counted_cash >= 0),
  difference     bigint not null,
  note           text,
  closed_by      uuid not null references app.staff(id),
  closed_at      timestamptz not null default now(),
  unique (branch_id, business_date),
  check (difference = 0 or note is not null)
);

create table app.gateway_settlements (                      -- rekonsiliasi (OW-19)
  id              uuid primary key default gen_random_uuid(),
  gateway         app.payment_gateway not null,
  settlement_date date not null,
  gateway_ref     text not null,
  payment_id      uuid references app.payments(id),
  gross           bigint not null,
  mdr             bigint not null default 0,
  net             bigint not null,
  match_status    app.settle_status not null default 'unsettled',
  checked_by      uuid references app.staff(id),
  checked_note    text,
  imported_at     timestamptz not null default now(),
  unique (gateway, gateway_ref)
);

-- ---------------------------------------------------------------------
-- KOMISI
-- ---------------------------------------------------------------------
create table app.commission_rules (
  id              uuid primary key default gen_random_uuid(),
  scope           app.commission_scope not null,
  service_id      uuid references app.services(id),
  staff_id        uuid references app.staff(id),          -- pengecualian per terapis (null = berlaku umum)
  type            app.discount_type not null,
  value           bigint not null check (value >= 0),
  effective_from  date not null,
  created_by      uuid references app.staff(id),
  created_at      timestamptz not null default now(),
  check (type <> 'percent' or value <= 100)
);

create table app.commissions (
  id           uuid primary key default gen_random_uuid(),
  staff_id     uuid not null references app.staff(id),
  session_id   uuid references app.sessions(id),
  invoice_id   uuid references app.invoices(id),
  refund_id    uuid references app.refunds(id),
  period       date not null,                              -- tanggal 1 bulan komisi
  amount       bigint not null,                            -- negatif untuk koreksi refund
  basis        jsonb,                                      -- aturan & nilai dasar yang dipakai
  status       app.commission_status not null default 'estimated',
  approved_by  uuid references app.staff(id),
  approved_at  timestamptz,
  paid_at      timestamptz,
  paid_note    text,
  created_at   timestamptz not null default now()
);
create index on app.commissions (staff_id, period);

-- ---------------------------------------------------------------------
-- OPERASIONAL: persetujuan, notifikasi, pesan keluar, audit, ekspor
-- ---------------------------------------------------------------------
create table app.approvals (
  id            uuid primary key default gen_random_uuid(),
  type          app.approval_type not null,
  branch_id     uuid references app.branches(id),
  subject_type  text not null,                             -- 'leave_request','refund','invoice','staff',...
  subject_id    uuid not null,
  payload       jsonb not null default '{}'::jsonb,        -- konteks yang ditampilkan di OW-06
  requested_by  uuid references app.staff(id),
  status        app.approval_status not null default 'pending',
  decided_by    uuid references app.staff(id),
  decided_at    timestamptz,
  reason        text,
  created_at    timestamptz not null default now(),
  check (status <> 'rejected' or reason is not null)
);
create index on app.approvals (status, type, created_at desc);
alter table app.leave_requests add constraint leave_approval_fk foreign key (approval_id) references app.approvals(id);
alter table app.refunds add constraint refund_approval_fk foreign key (approval_id) references app.approvals(id);

create table app.notifications (
  id              uuid primary key default gen_random_uuid(),
  recipient_type  app.subject_type not null check (recipient_type in ('staff','patient')),
  recipient_id    uuid not null,
  type            text not null,                           -- 'session.patient_arrived','booking.new','payment.paid',...
  title           text not null,
  body            text not null,
  deep_link       text,                                    -- 'onelotus://sessions/{id}'
  data            jsonb not null default '{}'::jsonb,
  read_at         timestamptz,
  deleted_at      timestamptz,
  created_at      timestamptz not null default now()
);
create index on app.notifications (recipient_type, recipient_id, created_at desc) where deleted_at is null;

create table app.notification_prefs (
  subject_type  app.subject_type not null,
  subject_id    uuid not null,
  type          text not null,
  enabled       boolean not null default true,
  primary key (subject_type, subject_id, type)
);
create table app.quiet_hours (
  subject_type  app.subject_type not null,
  subject_id    uuid not null,
  starts        time not null default '21:00',
  ends          time not null default '07:00',
  enabled       boolean not null default false,
  primary key (subject_type, subject_id)
);

create table app.announcements (
  id          uuid primary key default gen_random_uuid(),
  title       text not null,
  body        text not null,
  roles       app.staff_role[] not null,
  branch_ids  uuid[],
  send_at     timestamptz not null default now(),
  sent_at     timestamptz,
  created_by  uuid not null references app.staff(id),
  created_at  timestamptz not null default now()
);

create table app.message_outbox (                           -- WhatsApp/push/SMS dikirim worker, dengan retry
  id            uuid primary key default gen_random_uuid(),
  channel       app.channel not null,
  recipient     text not null,                             -- nomor WA / push token
  template_key  text,
  variables     jsonb not null default '{}'::jsonb,
  body          text,
  related_type  text,
  related_id    uuid,
  campaign_id   uuid,
  status        app.outbox_status not null default 'queued',
  attempts      int not null default 0,
  last_error    text,
  provider_ref  text,
  send_after    timestamptz not null default now(),
  sent_at       timestamptz,
  created_at    timestamptz not null default now()
);
create index on app.message_outbox (status, send_after) where status in ('queued','failed');

create table app.campaigns (                                -- pengingat massal (OW-20)
  id               uuid primary key default gen_random_uuid(),
  segment          jsonb not null,                         -- {"type":"inactive_days","days":30}
  template_id      uuid not null references app.templates(id),
  excluded_ids     uuid[] not null default '{}',
  recipient_count  int not null,
  created_by       uuid not null references app.staff(id),
  sent_at          timestamptz,
  created_at       timestamptz not null default now()
);

create table app.audit_logs (                               -- append-only
  id           bigint generated always as identity primary key,
  at           timestamptz not null default now(),
  actor_type   app.subject_type not null,
  actor_id     uuid,
  action       text not null,                             -- 'view','create','update','archive','delete','export','login','approve',...
  object_type  text not null,
  object_id    text,
  patient_id   uuid,
  branch_id    uuid,
  device_id    text,
  ip           inet,
  request_id   text,
  meta         jsonb not null default '{}'::jsonb
);
create index on app.audit_logs (at desc);
create index on app.audit_logs (actor_id, at desc);
create index on app.audit_logs (patient_id, at desc) where patient_id is not null;

create or replace function app.audit_logs_immutable() returns trigger language plpgsql as $$
begin
  raise exception 'audit_logs bersifat append-only';
end $$;
create trigger audit_logs_no_update before update or delete on app.audit_logs
  for each row execute function app.audit_logs_immutable();

create table app.exports (
  id                uuid primary key default gen_random_uuid(),
  requested_by      uuid not null references app.staff(id),
  report            text not null,
  params            jsonb not null,
  format            text not null check (format in ('pdf','xlsx')),
  include_contacts  boolean not null default false,
  reason            text,
  status            app.export_status not null default 'queued',
  file_path         text,
  created_at        timestamptz not null default now(),
  finished_at       timestamptz,
  check (not include_contacts or reason is not null)
);

create table app.account_deletion_requests (
  id                  uuid primary key default gen_random_uuid(),
  patient_account_id  uuid not null references app.patient_accounts(id),
  status              app.deletion_status not null default 'requested',
  note                text,
  requested_at        timestamptz not null default now(),
  processed_by        uuid references app.staff(id),
  processed_at        timestamptz
);

create table app.idempotency_keys (                         -- tulis offline & anti kirim-ganda
  key            text not null,
  subject_id     uuid not null,
  method         text not null,
  path           text not null,
  request_hash   text not null,
  status_code    int,
  response_body  jsonb,
  created_at     timestamptz not null default now(),
  primary key (subject_id, key)
);

create table app.referrals (
  id                   uuid primary key default gen_random_uuid(),
  referrer_patient_id  uuid not null references app.patients(id),
  referee_patient_id   uuid not null unique references app.patients(id),
  status               text not null default 'pending' check (status in ('pending','rewarded','void')),
  rewarded_at          timestamptz,
  created_at           timestamptz not null default now(),
  check (referrer_patient_id <> referee_patient_id)
);

-- ---------------------------------------------------------------------
-- TRIGGER updated_at/version
-- ---------------------------------------------------------------------
do $$
declare t text;
begin
  foreach t in array array['branches','staff','patients','services','packages','sessions','session_records','invoices'] loop
    execute format('create trigger %I_touch before update on app.%I for each row execute function app.touch_row()', t, t);
  end loop;
end $$;

-- payments: updated_at saja (tanpa version)
create or replace function app.touch_updated_at() returns trigger language plpgsql as $$
begin new.updated_at := now(); return new; end $$;
create trigger payments_touch before update on app.payments for each row execute function app.touch_updated_at();

-- ---------------------------------------------------------------------
-- VIEW bantu
-- ---------------------------------------------------------------------
create view app.v_points_balance as
  select patient_id, coalesce(sum(delta),0)::int as balance
  from app.points_ledger
  where expires_at is null or expires_at > now() or delta < 0
  group by patient_id;

create view app.v_patient_last_visit as
  select patient_id, max(scheduled_start) as last_visit_at
  from app.sessions where status = 'completed'
  group by patient_id;

-- ---------------------------------------------------------------------
-- KEAMANAN SUPABASE
-- Schema `app` jangan didaftarkan di Settings → API → Exposed schemas.
-- Tetap aktifkan RLS tanpa policy (deny-all) sebagai lapis kedua, dan
-- cabut akses anon/authenticated. API Go memakai role khusus.
-- ---------------------------------------------------------------------
do $$
declare r record;
begin
  for r in select tablename from pg_tables where schemaname = 'app' loop
    execute format('alter table app.%I enable row level security', r.tablename);
  end loop;
end $$;

do $$
begin
  if exists (select 1 from pg_roles where rolname = 'anon') then
    execute 'revoke all on schema app from anon, authenticated';
    execute 'revoke all on all tables in schema app from anon, authenticated';
  end if;
  if not exists (select 1 from pg_roles where rolname = 'onelotus_api') then
    create role onelotus_api login bypassrls;   -- set password lewat dashboard / secret manager
  end if;
end $$;
grant usage on schema app to onelotus_api;
grant select, insert, update, delete on all tables in schema app to onelotus_api;
grant usage, select on all sequences in schema app to onelotus_api;
revoke update, delete on app.audit_logs from onelotus_api;
alter default privileges in schema app grant select, insert, update, delete on tables to onelotus_api;
alter default privileges in schema app grant usage, select on sequences to onelotus_api;
