-- ============================================================================
-- ONE LOTUS MOBILE — ALL-IN-ONE DATABASE SCHEMA & SEED
-- ============================================================================
-- Arsitektur Schema:
--   1. Schema `public` (20 Tabel Inti) : Tampil di Supabase Table Editor.
--      Berisi tabel utama operasional aplikasi (Cabang, Auth, Pasien, Layanan,
--      Booking, Sesi, Rekam Medis, Tagihan & Pembayaran).
--   2. Schema `sys` (Tabel Pendukung)  : Disembunyikan dari tampilan `public`
--      agar Supabase Table Editor tetap bersih & rapi, namun otomatis terbaca
--      oleh backend Go melalui `search_path = public, sys`.
--   3. Semua relasi memiliki `ON DELETE CASCADE` / `ON DELETE SET NULL` agar
--      penghapusan data saat testing (misal hapus pasien/booking) bisa langsung
--      1 klik tanpa terhalang error Foreign Key.
-- ============================================================================

-- ----------------------------------------------------------------------------
-- 0. RESET TOTAL (HAPUS TABEL LAMA & SAMPAH)
-- ----------------------------------------------------------------------------
DROP SCHEMA IF EXISTS sys CASCADE;
CREATE SCHEMA sys;

-- Pastikan koneksi default mencari ke `public`, `sys`, dan `extensions`
SET search_path TO public, sys, extensions;

-- Hapus view & tabel lama di public (termasuk tabel warisan Laravel & web_*)
DROP VIEW IF EXISTS public.v_patient_last_visit CASCADE;
DROP VIEW IF EXISTS public.v_points_balance CASCADE;

DO $$
DECLARE
  r RECORD;
BEGIN
  FOR r IN (
    SELECT tablename FROM pg_tables WHERE schemaname = 'public'
  ) LOOP
    EXECUTE 'DROP TABLE IF EXISTS public.' || quote_ident(r.tablename) || ' CASCADE';
  END LOOP;
END $$;

DROP SEQUENCE IF EXISTS public.patient_number_seq CASCADE;

-- Hapus tipe ENUM lama jika ada
DO $$
DECLARE
  r RECORD;
BEGIN
  FOR r IN (
    SELECT pt.typname FROM pg_type pt
    JOIN pg_namespace n ON n.oid = pt.typnamespace
    WHERE n.nspname = 'public' AND pt.typtype = 'e'
  ) LOOP
    EXECUTE 'DROP TYPE IF EXISTS public.' || quote_ident(r.typname) || ' CASCADE';
  END LOOP;
END $$;

CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- ----------------------------------------------------------------------------
-- 1. TIPE ENUM & FUNGSI TRIGGER
-- ----------------------------------------------------------------------------
CREATE TYPE public.staff_role        AS ENUM ('owner','admin','therapist','cashier');
CREATE TYPE public.record_status     AS ENUM ('active','inactive');
CREATE TYPE public.gender            AS ENUM ('male','female');
CREATE TYPE public.location_type     AS ENUM ('clinic','home_visit');
CREATE TYPE public.session_status    AS ENUM ('pending_confirmation','scheduled','arrived','in_progress','completed','cancelled','no_show');
CREATE TYPE public.booking_status    AS ENUM ('pending','accepted','proposed','rejected','expired','cancelled');
CREATE TYPE public.booking_source    AS ENUM ('patient_app','website','staff');
CREATE TYPE public.injury_cause      AS ENUM ('sport','fall','work','accident','other');
CREATE TYPE public.duration_unit     AS ENUM ('day','week','month','year');
CREATE TYPE public.body_mode         AS ENUM ('treated','calming');
CREATE TYPE public.body_side         AS ENUM ('l','r','c');
CREATE TYPE public.attachment_kind   AS ENUM ('xray','photo','voice','document','video','transfer_proof');
CREATE TYPE public.attachment_owner  AS ENUM ('session','patient','intake','payment','home_visit','exercise','refund');
CREATE TYPE public.upload_status     AS ENUM ('pending','uploaded','failed');
CREATE TYPE public.invoice_kind      AS ENUM ('session','package','booking_dp','manual');
CREATE TYPE public.invoice_status    AS ENUM ('draft','unpaid','awaiting_payment','partially_paid','paid','cancelled','partially_refunded','refunded');
CREATE TYPE public.item_kind         AS ENUM ('service','extra_point','injury_surcharge','transport','package','adjustment');
CREATE TYPE public.payment_method    AS ENUM ('cash','qris','va','transfer_manual','package','points','payment_link','ewallet');
CREATE TYPE public.payment_status    AS ENUM ('pending','succeeded','failed','expired','awaiting_verification','rejected','cancelled');
CREATE TYPE public.payment_gateway   AS ENUM ('tripay');
CREATE TYPE public.collect_location  AS ENUM ('clinic','home_visit','online');
CREATE TYPE public.refund_status     AS ENUM ('requested','approved','rejected','processed');
CREATE TYPE public.refund_kind       AS ENUM ('full','partial');
CREATE TYPE public.ownership_status  AS ENUM ('pending_payment','active','exhausted','expired','refunded');
CREATE TYPE public.points_reason     AS ENUM ('earn','redeem','redeem_reversal','refund_reversal','expire','referral','adjust');
CREATE TYPE public.discount_type     AS ENUM ('percent','amount');
CREATE TYPE public.commission_scope  AS ENUM ('service','home_visit','extra_point');
CREATE TYPE public.commission_status AS ENUM ('estimated','approved','paid');
CREATE TYPE public.handover_status   AS ENUM ('carried','handed_over','received','received_with_diff');
CREATE TYPE public.approval_type     AS ENUM ('leave','refund','manual_discount','commission','password_reset','cash_difference','exercise_proposal','transfer_verification');
CREATE TYPE public.approval_status   AS ENUM ('pending','approved','rejected');
CREATE TYPE public.leave_status      AS ENUM ('pending','approved','rejected','cancelled');
CREATE TYPE public.template_kind     AS ENUM ('treatment','analysis_quick','conclusion_quick','equipment_checklist','wa_message');
CREATE TYPE public.channel           AS ENUM ('whatsapp','push','sms','email');
CREATE TYPE public.outbox_status     AS ENUM ('queued','sending','sent','failed','cancelled');
CREATE TYPE public.subject_type      AS ENUM ('staff','patient','system','public');
CREATE TYPE public.intake_status     AS ENUM ('new','processed','merged','rejected');
CREATE TYPE public.program_status    AS ENUM ('active','ended','cancelled');
CREATE TYPE public.settle_status     AS ENUM ('matched','mismatch','unsettled','checked');
CREATE TYPE public.export_status     AS ENUM ('queued','processing','ready','failed');
CREATE TYPE public.deletion_status   AS ENUM ('requested','processing','done','rejected');

CREATE OR REPLACE FUNCTION public.touch_row() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  IF TG_OP = 'UPDATE' THEN
    NEW.version := OLD.version + 1;
  END IF;
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION public.touch_updated_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$;

-- ============================================================================
-- BAGIAN 1: 20 TABEL INTI DI SCHEMA `public` (TAMPIL DI SUPABASE TABLE EDITOR)
-- ============================================================================

-- [1/20] app_config: Menyimpan pengaturan global aplikasi (versi minimum app, aturan booking, batas waktu QRIS).
CREATE TABLE public.app_config (
  key         text PRIMARY KEY,
  value       jsonb NOT NULL,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid
);

-- [2/20] branches: Data cabang klinik One Lotus (alamat, titik GPS, jam operasional harian, tarif transport home visit).
CREATE TABLE public.branches (
  id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code                   text NOT NULL UNIQUE CHECK (code ~ '^[A-Z]{2,5}$'),
  name                   text NOT NULL,
  address                text NOT NULL,
  lat                    double precision NOT NULL,
  lng                    double precision NOT NULL,
  phone_wa               text,
  timezone               text NOT NULL DEFAULT 'Asia/Jakarta',
  opening_hours          jsonb NOT NULL DEFAULT '{}'::jsonb,
  checkin_radius_m       int  NOT NULL DEFAULT 200 CHECK (checkin_radius_m BETWEEN 50 AND 1000),
  transport_rate_per_km  bigint NOT NULL DEFAULT 0 CHECK (transport_rate_per_km >= 0),
  home_visit_max_km      numeric(6,2),
  is_active              boolean NOT NULL DEFAULT true,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now(),
  version                int NOT NULL DEFAULT 1
);

-- [3/20] rooms: Daftar ruangan terapi di tiap cabang beserta kapasitas bed/pasien per ruangan.
CREATE TABLE public.rooms (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  branch_id   uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  name        text NOT NULL,
  capacity    int NOT NULL DEFAULT 1 CHECK (capacity >= 1),
  is_active   boolean NOT NULL DEFAULT true,
  UNIQUE (branch_id, name)
);

-- [4/20] staff: Data akun staf klinik (Terapis, Kasir/Front Desk, Owner).
CREATE TABLE public.staff (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  legacy_user_id        bigint UNIQUE,
  name                  text NOT NULL CHECK (length(name) BETWEEN 2 AND 100),
  username              citext NOT NULL UNIQUE CHECK (username ~ '^[a-z0-9.]{4,30}$'),
  password_hash         text NOT NULL,
  must_change_password  boolean NOT NULL DEFAULT true,
  phone                 text,
  photo_path            text,
  status                public.record_status NOT NULL DEFAULT 'active',
  failed_login_count    int NOT NULL DEFAULT 0,
  locked_until          timestamptz,
  password_changed_at   timestamptz,
  last_login_at         timestamptz,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  version               int NOT NULL DEFAULT 1
);

-- [5/20] staff_roles: Pemetaan peran/jabatan staf (owner/cashier/therapist) pada cabang tertentu.
CREATE TABLE public.staff_roles (
  staff_id   uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  branch_id  uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  role       public.staff_role NOT NULL,
  PRIMARY KEY (staff_id, branch_id, role)
);

-- [6/20] auth_sessions: Menyimpan sesi login aktif (refresh token & perangkat) milik staf maupun pasien.
CREATE TABLE public.auth_sessions (
  id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  subject_type           public.subject_type NOT NULL CHECK (subject_type IN ('staff','patient')),
  subject_id             uuid NOT NULL,
  refresh_token_hash     text NOT NULL UNIQUE,
  previous_refresh_hash  text,
  device_id              text NOT NULL,
  device_name            text,
  platform               text CHECK (platform IN ('android','ios','web')),
  app_version            text,
  push_token             text,
  created_at             timestamptz NOT NULL DEFAULT now(),
  last_used_at           timestamptz NOT NULL DEFAULT now(),
  expires_at             timestamptz NOT NULL,
  revoked_at             timestamptz
);
CREATE INDEX ON public.auth_sessions (subject_type, subject_id) WHERE revoked_at IS NULL;
CREATE INDEX auth_sessions_previous_refresh_hash_idx ON public.auth_sessions (previous_refresh_hash) WHERE previous_refresh_hash IS NOT NULL;

-- [7/20] otp_codes: Menyimpan kode OTP 6 digit untuk registrasi, reset password, ubah nomor, atau hapus akun pasien.
CREATE TABLE public.otp_codes (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  phone        text NOT NULL,
  purpose      text NOT NULL CHECK (purpose IN ('register','reset_password','change_phone','delete_account')),
  code_hash    text NOT NULL,
  attempts     int NOT NULL DEFAULT 0,
  expires_at   timestamptz NOT NULL,
  consumed_at  timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON public.otp_codes (phone, created_at DESC);

-- [8/20] patients: Data profil utama pasien (identitas, kontak, TB/BB, pekerjaan, hobi, catatan alergi/medis).

CREATE TABLE public.patients (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  -- Nomor pasien (Laravel: nomor). NULL = pendaftaran form web / aplikasi belum disetujui terapis/admin.
  number             int UNIQUE,
  legacy_id          bigint UNIQUE,
  name               text NOT NULL CHECK (legacy_id IS NOT NULL OR length(name) BETWEEN 2 AND 100),
  birth_date         date CHECK (birth_date <= current_date AND birth_date > current_date - interval '120 years'),
  birth_place        text,
  gender             public.gender NOT NULL,
  phone              text CHECK (phone ~ '^\+62[0-9]{8,13}$'),
  phone_last4        text GENERATED ALWAYS AS (right(phone, 4)) STORED,
  address            text,
  address_lat        double precision,
  address_lng        double precision,
  emergency_contact  jsonb,
  height_cm          smallint CHECK (height_cm BETWEEN 50 AND 250),
  weight_kg          numeric(5,1) CHECK (weight_kg BETWEEN 2 AND 300),
  occupation         text,
  hobby              text,
  referral_source    text,
  referral_code      text UNIQUE,
  home_branch_id     uuid REFERENCES public.branches(id) ON DELETE SET NULL,
  medical_alert      text,
  promo_opt_in       boolean NOT NULL DEFAULT false,
  is_archived        boolean NOT NULL DEFAULT false,
  archived_at        timestamptz,
  archived_by        uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  merged_into_id     uuid REFERENCES public.patients(id) ON DELETE SET NULL,
  created_by         uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  version            int NOT NULL DEFAULT 1,
  CHECK (legacy_id IS NOT NULL OR birth_date IS NOT NULL)
);
CREATE INDEX patients_name_trgm_idx ON public.patients USING gin (name gin_trgm_ops);
CREATE INDEX ON public.patients (phone);
CREATE INDEX ON public.patients (birth_date, lower(name));

-- [9/20] patient_accounts: Akun autentikasi aplikasi mobile pasien (nomor HP, password hash, dan tautan ke tabel `patients`).
CREATE TABLE public.patient_accounts (
  id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  phone                  text NOT NULL UNIQUE CHECK (phone ~ '^\+62[0-9]{8,13}$'),
  patient_id             uuid UNIQUE REFERENCES public.patients(id) ON DELETE SET NULL,
  link_failed_attempts   int NOT NULL DEFAULT 0,
  password_hash          text,
  failed_login_count     int NOT NULL DEFAULT 0,
  locked_until           timestamptz,
  created_at             timestamptz NOT NULL DEFAULT now(),
  last_login_at          timestamptz,
  deleted_at             timestamptz
);

-- [10/20] patient_addresses: Daftar alamat tersimpan milik pasien ( beserta koordinat GPS) untuk pemesanan Home Visit.
CREATE TABLE public.patient_addresses (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  patient_id  uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  label       text NOT NULL DEFAULT 'Rumah',
  address     text NOT NULL,
  lat         double precision NOT NULL,
  lng         double precision NOT NULL,
  landmark    text,
  is_default  boolean NOT NULL DEFAULT false,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- [11/20] consents: Riwayat persetujuan kebijakan privasi & pemrosesan data medis pasien (kepatuhan UU PDP).
CREATE TABLE public.consents (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  patient_id      uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  policy_version  text NOT NULL,
  health_data     boolean NOT NULL,
  reminders       boolean NOT NULL,
  promo           boolean NOT NULL DEFAULT false,
  source          text NOT NULL CHECK (source IN ('intake_web','patient_app','staff_form','legacy')),
  accepted_at     timestamptz NOT NULL DEFAULT now(),
  ip              inet,
  user_agent      text
);
CREATE INDEX ON public.consents (patient_id, accepted_at DESC);

-- [12/20] services: Master katalog layanan terapi (nama layanan, durasi menit, harga reguler, harga member, izin home visit).
CREATE TABLE public.services (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name                  text NOT NULL,
  category              text,
  duration_min          int NOT NULL CHECK (duration_min > 0 AND duration_min % 15 = 0),
  price                 bigint NOT NULL CHECK (price >= 0),
  price_per_extra_point bigint NOT NULL DEFAULT 0 CHECK (price_per_extra_point >= 0),
  injury_surcharge      bigint NOT NULL DEFAULT 0 CHECK (injury_surcharge >= 0),
  member_price          bigint CHECK (member_price >= 0),
  home_visit_allowed    boolean NOT NULL DEFAULT false,
  is_active             boolean NOT NULL DEFAULT true,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  version               int NOT NULL DEFAULT 1
);

-- [13/20] service_branches: Menentukan layanan mana saja yang tersedia di masing-masing cabang klinik.
CREATE TABLE public.service_branches (
  service_id  uuid NOT NULL REFERENCES public.services(id) ON DELETE CASCADE,
  branch_id   uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  PRIMARY KEY (service_id, branch_id)
);

-- [14/20] body_areas: Master bagian/anatomi tubuh untuk visualisasi Body Map pada pencatatan rekam medis.
CREATE TABLE public.body_areas (
  code        text PRIMARY KEY,
  name        text NOT NULL,
  sort_order  int NOT NULL DEFAULT 0,
  is_active   boolean NOT NULL DEFAULT true
);

-- [15/20] bookings: Data pengajuan booking dari aplikasi pasien / website beserta keluhan awal & waktu yang diminta.
CREATE TABLE public.bookings (
  id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  source              public.booking_source NOT NULL,
  branch_id           uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  patient_id          uuid REFERENCES public.patients(id) ON DELETE CASCADE,
  guest               jsonb,
  service_id          uuid NOT NULL REFERENCES public.services(id) ON DELETE CASCADE,
  location_type       public.location_type NOT NULL DEFAULT 'clinic',
  address             jsonb,
  preferred_staff_id  uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  requested_start     timestamptz NOT NULL,
  proposed_start      timestamptz,
  note                text,
  status              public.booking_status NOT NULL DEFAULT 'pending',
  reject_reason       text,
  dp_invoice_id       uuid,
  intake              jsonb,       -- isian keluhan form web (menu Formulir)
  approved_at         timestamptz, -- disetujui terapis/admin di menu Formulir
  approved_by         uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  session_id          uuid,
  responded_by        uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  responded_at        timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(),
  CHECK (patient_id IS NOT NULL OR guest IS NOT NULL)
);
CREATE INDEX ON public.bookings (branch_id, status, requested_start);

-- [16/20] sessions: Jadwal sesi terapi resmi di klinik maupun home visit (terapis, ruangan, jam mulai-selesai, status kehadiran).
CREATE TABLE public.sessions (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  branch_id             uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  patient_id            uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  service_id            uuid NOT NULL REFERENCES public.services(id) ON DELETE CASCADE,
  therapist_id          uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  room_id               uuid REFERENCES public.rooms(id) ON DELETE SET NULL,
  location_type         public.location_type NOT NULL DEFAULT 'clinic',
  address               jsonb,
  scheduled_start       timestamptz NOT NULL,
  scheduled_end         timestamptz NOT NULL CHECK (scheduled_end > scheduled_start),
  status                public.session_status NOT NULL DEFAULT 'scheduled',
  status_reason         text,
  is_walk_in            boolean NOT NULL DEFAULT false,
  booking_id            uuid REFERENCES public.bookings(id) ON DELETE SET NULL,
  rescheduled_from_id   uuid REFERENCES public.sessions(id) ON DELETE SET NULL,
  needs_action          boolean NOT NULL DEFAULT false,
  arrived_at            timestamptz,
  started_at            timestamptz,
  ended_at              timestamptz,
  price_snapshot        jsonb,
  created_by            uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  version               int NOT NULL DEFAULT 1
);
CREATE INDEX ON public.sessions (branch_id, scheduled_start);
CREATE INDEX ON public.sessions (therapist_id, scheduled_start);
CREATE INDEX ON public.sessions (patient_id, scheduled_start DESC);
CREATE UNIQUE INDEX sessions_one_running_per_therapist ON public.sessions (therapist_id) WHERE status = 'in_progress';
ALTER TABLE public.bookings ADD CONSTRAINT bookings_session_fk FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE SET NULL;

-- [17/20] session_records: Catatan klinis/rekam medis yang diisi terapis saat sesi (keluhan, analisa, kesimpulan, nyeri 0-10).
CREATE TABLE public.session_records (
  session_id              uuid PRIMARY KEY REFERENCES public.sessions(id) ON DELETE CASCADE,
  complaint               text NOT NULL,
  injury_id               uuid,
  cause                   public.injury_cause,
  cause_note              text,
  injury_duration_value   smallint,
  injury_duration_unit    public.duration_unit,
  analysis                text,
  conclusion              text,
  pain_before             smallint CHECK (pain_before BETWEEN 0 AND 10),
  pain_after              smallint CHECK (pain_after BETWEEN 0 AND 10),
  treatments              text[] NOT NULL DEFAULT '{}',
  treatment_note          text,
  extra_points            smallint NOT NULL DEFAULT 0 CHECK (extra_points >= 0),
  injury_surcharge        boolean NOT NULL DEFAULT false,
  summary_sent_at         timestamptz,
  created_by              uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  created_at              timestamptz NOT NULL DEFAULT now(),
  updated_at              timestamptz NOT NULL DEFAULT now(),
  version                 int NOT NULL DEFAULT 1,
  deleted_at              timestamptz,
  deleted_by              uuid REFERENCES public.staff(id) ON DELETE SET NULL
);

-- [18/20] session_body_areas: Daftar titik anatomi tubuh yang diterapi/diberi tindakan pada suatu rekam medis sesi.
CREATE TABLE public.session_body_areas (
  session_id  uuid NOT NULL REFERENCES public.session_records(session_id) ON DELETE CASCADE,
  area_code   text NOT NULL REFERENCES public.body_areas(code) ON DELETE CASCADE,
  side        public.body_side NOT NULL,
  mode        public.body_mode NOT NULL,
  PRIMARY KEY (session_id, area_code, side, mode)
);

-- [19/20] invoices: Data tagihan pasien untuk sesi terapi / pembelian paket (subtotal, potongan, total, sisa tagihan).
CREATE TABLE public.invoices (
  id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  number                   text UNIQUE,
  branch_id                uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  patient_id               uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  session_id               uuid UNIQUE REFERENCES public.sessions(id) ON DELETE SET NULL,
  kind                     public.invoice_kind NOT NULL,
  status                   public.invoice_status NOT NULL DEFAULT 'draft',
  subtotal                 bigint NOT NULL DEFAULT 0 CHECK (subtotal >= 0),
  member_discount          bigint NOT NULL DEFAULT 0 CHECK (member_discount >= 0),
  voucher_id               uuid,
  voucher_discount         bigint NOT NULL DEFAULT 0 CHECK (voucher_discount >= 0),
  manual_discount          bigint NOT NULL DEFAULT 0 CHECK (manual_discount >= 0),
  manual_discount_reason   text,
  manual_discount_status   text CHECK (manual_discount_status IN ('none','pending_approval','approved','rejected')) DEFAULT 'none',
  points_used              int NOT NULL DEFAULT 0 CHECK (points_used >= 0),
  points_discount          bigint NOT NULL DEFAULT 0 CHECK (points_discount >= 0),
  total                    bigint NOT NULL DEFAULT 0 CHECK (total >= 0),
  paid_amount              bigint NOT NULL DEFAULT 0 CHECK (paid_amount >= 0),
  refunded_amount          bigint NOT NULL DEFAULT 0 CHECK (refunded_amount >= 0),
  balance                  bigint GENERATED ALWAYS AS (greatest(total - paid_amount, 0)) STORED,
  issued_at                timestamptz,
  issued_by                uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  paid_at                  timestamptz,
  cancelled_at             timestamptz,
  cancel_reason            text,
  business_date            date,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  version                  int NOT NULL DEFAULT 1,
  CHECK (status <> 'cancelled' OR cancel_reason IS NOT NULL)
);
CREATE INDEX ON public.invoices (branch_id, status, created_at DESC);
CREATE INDEX ON public.invoices (patient_id, created_at DESC);
ALTER TABLE public.bookings ADD CONSTRAINT bookings_dp_invoice_fk FOREIGN KEY (dp_invoice_id) REFERENCES public.invoices(id) ON DELETE SET NULL;

-- [20/20] payments: Transaksi pembayaran tagihan (Tunai, QRIS Tripay, Virtual Account, Transfer Manual).
CREATE TABLE public.payments (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  invoice_id            uuid NOT NULL REFERENCES public.invoices(id) ON DELETE CASCADE,
  method                public.payment_method NOT NULL,
  amount                bigint NOT NULL CHECK (amount > 0),
  status                public.payment_status NOT NULL DEFAULT 'pending',
  cash_received         bigint,
  change_given          bigint,
  package_ownership_id  uuid,
  points_used           int,
  gateway               public.payment_gateway,
  gateway_ref           text,
  gateway_payload       jsonb,
  qr_string             text,
  va_bank               text,
  va_number             text,
  payment_url           text,
  expires_at            timestamptz,
  bank_name             text,
  proof_attachment_id   uuid,
  verified_by           uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  verified_at           timestamptz,
  reject_reason         text,
  collected_by          uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  collected_at_location public.collect_location NOT NULL DEFAULT 'clinic',
  paid_at               timestamptz,
  offline_created_at    timestamptz,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  UNIQUE (gateway, gateway_ref)
);
CREATE INDEX ON public.payments (invoice_id);
CREATE INDEX ON public.payments (status, expires_at) WHERE status IN ('pending','awaiting_verification');
CREATE UNIQUE INDEX payments_one_pending_gateway ON public.payments (invoice_id) WHERE status = 'pending' AND method IN ('qris','va','payment_link','ewallet');


-- ============================================================================
-- BAGIAN 2: TABEL PENDUKUNG & SISTEM DI SCHEMA `sys`
-- (Disembunyikan dari tampilan `public` Supabase agar tidak berantakan,
--  namun menjaga seluruh fitur tambahan & background job backend Go berjalan)
-- ============================================================================

CREATE TABLE sys.injuries (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  patient_id      uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  title           text NOT NULL,
  cause           public.injury_cause,
  cause_note      text,
  duration_value  smallint CHECK (duration_value > 0),
  duration_unit   public.duration_unit,
  first_seen_on   date NOT NULL DEFAULT current_date,
  resolved_on     date,
  created_at      timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE public.session_records ADD CONSTRAINT session_records_injury_fk FOREIGN KEY (injury_id) REFERENCES sys.injuries(id) ON DELETE SET NULL;

CREATE TABLE sys.packages (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name           text NOT NULL,
  session_count  int NOT NULL CHECK (session_count >= 1),
  valid_days     int NOT NULL CHECK (valid_days >= 1),
  price          bigint NOT NULL CHECK (price >= 0),
  is_active      boolean NOT NULL DEFAULT true,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  version        int NOT NULL DEFAULT 1
);

CREATE TABLE sys.package_services (
  package_id  uuid NOT NULL REFERENCES sys.packages(id) ON DELETE CASCADE,
  service_id  uuid NOT NULL REFERENCES public.services(id) ON DELETE CASCADE,
  PRIMARY KEY (package_id, service_id)
);

CREATE TABLE sys.package_branches (
  package_id  uuid NOT NULL REFERENCES sys.packages(id) ON DELETE CASCADE,
  branch_id   uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  PRIMARY KEY (package_id, branch_id)
);

CREATE TABLE sys.templates (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind        public.template_kind NOT NULL,
  service_id  uuid REFERENCES public.services(id) ON DELETE CASCADE,
  key         text NOT NULL,
  title       text NOT NULL,
  content     jsonb NOT NULL,
  is_active   boolean NOT NULL DEFAULT true,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (kind, key, service_id)
);

CREATE TABLE sys.exercises (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name                  text NOT NULL,
  body_area_codes       text[] NOT NULL DEFAULT '{}',
  level                 text CHECK (level IN ('easy','medium','hard')),
  video_path            text,
  video_url             text,
  steps                 jsonb NOT NULL DEFAULT '[]'::jsonb,
  default_sets          smallint,
  default_reps          smallint,
  default_duration_sec  int,
  warnings              text,
  status                text NOT NULL DEFAULT 'approved' CHECK (status IN ('proposed','approved','rejected','archived')),
  proposed_by           uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  created_at            timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.availability_blocks (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  staff_id    uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  branch_id   uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  starts_at   timestamptz NOT NULL,
  ends_at     timestamptz NOT NULL CHECK (ends_at > starts_at),
  rrule       text,
  reason      text,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.leave_requests (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  staff_id     uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  starts_at    timestamptz NOT NULL,
  ends_at      timestamptz NOT NULL CHECK (ends_at > starts_at),
  all_day      boolean NOT NULL DEFAULT true,
  reason_code  text NOT NULL,
  note         text,
  status       public.leave_status NOT NULL DEFAULT 'pending',
  approval_id  uuid,
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.reschedule_requests (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  session_id     uuid NOT NULL REFERENCES public.sessions(id) ON DELETE CASCADE,
  requested_by   uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  reason         text NOT NULL,
  proposed_start timestamptz,
  status         text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','done','rejected')),
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.home_visits (
  session_id            uuid PRIMARY KEY REFERENCES public.sessions(id) ON DELETE CASCADE,
  checkin_at            timestamptz,
  checkin_lat           double precision,
  checkin_lng           double precision,
  checkin_accuracy_m    real,
  checkin_distance_m    real,
  checkin_manual_reason text,
  checkout_at           timestamptz,
  distance_km           numeric(6,2),
  transport_fee         bigint NOT NULL DEFAULT 0,
  cancelled_on_site     boolean NOT NULL DEFAULT false,
  cancel_reason         text,
  checklist             jsonb NOT NULL DEFAULT '[]'::jsonb
);

CREATE TABLE sys.session_record_revisions (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  session_id  uuid NOT NULL REFERENCES public.session_records(session_id) ON DELETE CASCADE,
  kind        text NOT NULL CHECK (kind IN ('edit','addendum','conflict_copy','delete')),
  version     int,
  snapshot    jsonb,
  actor_id    uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  device_id   text,
  at          timestamptz NOT NULL DEFAULT now()
);

-- Pemeriksaan (Laravel: perawatan). Data lama Laravel + pemeriksaan baru dari menu staf.
CREATE TABLE public.pemeriksaan (
  id              bigserial PRIMARY KEY,
  patient_id      uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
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
  booking_id      uuid REFERENCES public.bookings(id) ON DELETE SET NULL,
  created_by      uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pemeriksaan_patient_idx ON public.pemeriksaan (patient_id, record_date DESC);
CREATE INDEX pemeriksaan_date_idx ON public.pemeriksaan (record_date);

CREATE TABLE sys.attachments (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner_type       public.attachment_owner NOT NULL,
  owner_id         uuid NOT NULL,
  kind             public.attachment_kind NOT NULL,
  storage_path     text NOT NULL UNIQUE,
  mime             text NOT NULL,
  size_bytes       bigint NOT NULL CHECK (size_bytes > 0),
  duration_sec     int,
  status           public.upload_status NOT NULL DEFAULT 'pending',
  uploaded_by_type public.subject_type NOT NULL,
  uploaded_by      uuid,
  created_at       timestamptz NOT NULL DEFAULT now(),
  uploaded_at      timestamptz
);

CREATE TABLE sys.exercise_programs (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  patient_id  uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  session_id  uuid REFERENCES public.sessions(id) ON DELETE SET NULL,
  staff_id    uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  starts_on   date NOT NULL,
  ends_on     date NOT NULL CHECK (ends_on >= starts_on),
  note        text,
  status      public.program_status NOT NULL DEFAULT 'active',
  sent_at     timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.exercise_program_items (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  program_id    uuid NOT NULL REFERENCES sys.exercise_programs(id) ON DELETE CASCADE,
  exercise_id   uuid NOT NULL REFERENCES sys.exercises(id) ON DELETE CASCADE,
  sets          smallint,
  reps          smallint,
  duration_sec  int,
  per_day       smallint NOT NULL DEFAULT 1 CHECK (per_day BETWEEN 1 AND 10),
  sort_order    int NOT NULL DEFAULT 0
);

CREATE TABLE sys.exercise_logs (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  program_item_id  uuid NOT NULL REFERENCES sys.exercise_program_items(id) ON DELETE CASCADE,
  log_date         date NOT NULL,
  done             boolean NOT NULL DEFAULT true,
  note             text CHECK (length(note) <= 300),
  pain_flag        boolean NOT NULL DEFAULT false,
  created_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (program_item_id, log_date)
);

CREATE TABLE sys.vouchers (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code               citext NOT NULL UNIQUE CHECK (code ~ '^[A-Z0-9]{3,20}$'),
  type               public.discount_type NOT NULL,
  value              bigint NOT NULL CHECK (value > 0),
  min_amount         bigint NOT NULL DEFAULT 0,
  service_ids        uuid[],
  branch_ids         uuid[],
  starts_at          timestamptz NOT NULL,
  ends_at            timestamptz NOT NULL CHECK (ends_at > starts_at),
  quota_total        int,
  quota_per_patient  int,
  is_active          boolean NOT NULL DEFAULT true,
  created_at         timestamptz NOT NULL DEFAULT now(),
  CHECK (type <> 'percent' OR value <= 100)
);
ALTER TABLE public.invoices ADD CONSTRAINT invoices_voucher_fk FOREIGN KEY (voucher_id) REFERENCES sys.vouchers(id) ON DELETE SET NULL;

CREATE TABLE sys.invoice_items (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  invoice_id   uuid NOT NULL REFERENCES public.invoices(id) ON DELETE CASCADE,
  kind         public.item_kind NOT NULL,
  service_id   uuid REFERENCES public.services(id) ON DELETE SET NULL,
  package_id   uuid REFERENCES sys.packages(id) ON DELETE SET NULL,
  description  text NOT NULL,
  qty          int NOT NULL DEFAULT 1 CHECK (qty >= 1),
  unit_price   bigint NOT NULL,
  amount       bigint NOT NULL,
  sort_order   int NOT NULL DEFAULT 0,
  CHECK (amount = qty * unit_price)
);

CREATE TABLE sys.package_ownerships (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  patient_id      uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  package_id      uuid NOT NULL REFERENCES sys.packages(id) ON DELETE CASCADE,
  branch_id       uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  invoice_id      uuid REFERENCES public.invoices(id) ON DELETE SET NULL,
  sessions_total  int NOT NULL CHECK (sessions_total >= 1),
  sessions_used   int NOT NULL DEFAULT 0 CHECK (sessions_used >= 0),
  starts_on       date NOT NULL,
  expires_on      date NOT NULL CHECK (expires_on >= starts_on),
  status          public.ownership_status NOT NULL DEFAULT 'pending_payment',
  created_at      timestamptz NOT NULL DEFAULT now(),
  CHECK (sessions_used <= sessions_total)
);
ALTER TABLE public.payments ADD CONSTRAINT payments_package_ownership_fk FOREIGN KEY (package_ownership_id) REFERENCES sys.package_ownerships(id) ON DELETE SET NULL;
ALTER TABLE public.payments ADD CONSTRAINT payments_proof_attachment_fk FOREIGN KEY (proof_attachment_id) REFERENCES sys.attachments(id) ON DELETE SET NULL;

CREATE TABLE sys.package_usages (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  package_ownership_id  uuid NOT NULL REFERENCES sys.package_ownerships(id) ON DELETE CASCADE,
  session_id            uuid REFERENCES public.sessions(id) ON DELETE SET NULL,
  payment_id            uuid REFERENCES public.payments(id) ON DELETE SET NULL,
  used_at               timestamptz NOT NULL DEFAULT now(),
  reversed_at           timestamptz
);

CREATE TABLE sys.points_ledger (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  patient_id  uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  delta       int NOT NULL CHECK (delta <> 0),
  reason      public.points_reason NOT NULL,
  invoice_id  uuid REFERENCES public.invoices(id) ON DELETE SET NULL,
  payment_id  uuid REFERENCES public.payments(id) ON DELETE SET NULL,
  expires_at  timestamptz,
  note        text,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.voucher_redemptions (
  voucher_id  uuid NOT NULL REFERENCES sys.vouchers(id) ON DELETE CASCADE,
  invoice_id  uuid NOT NULL REFERENCES public.invoices(id) ON DELETE CASCADE,
  patient_id  uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  amount      bigint NOT NULL,
  redeemed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (voucher_id, invoice_id)
);

CREATE TABLE sys.receipt_counters (
  branch_id   uuid PRIMARY KEY REFERENCES public.branches(id) ON DELETE CASCADE,
  last_value  int NOT NULL DEFAULT 0
);

CREATE TABLE sys.receipts (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  invoice_id   uuid NOT NULL REFERENCES public.invoices(id) ON DELETE CASCADE,
  branch_id    uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  number       text NOT NULL UNIQUE,
  issued_at    timestamptz NOT NULL DEFAULT now(),
  snapshot     jsonb NOT NULL,
  pdf_path     text,
  last_sent_at timestamptz
);

CREATE TABLE sys.refunds (
  id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  invoice_id           uuid NOT NULL REFERENCES public.invoices(id) ON DELETE CASCADE,
  payment_id           uuid REFERENCES public.payments(id) ON DELETE SET NULL,
  kind                 public.refund_kind NOT NULL,
  amount               bigint NOT NULL CHECK (amount > 0),
  reason_code          text NOT NULL,
  note                 text,
  method               text NOT NULL CHECK (method IN ('gateway','cash','transfer_manual','package_quota','points')),
  proof_attachment_id  uuid REFERENCES sys.attachments(id) ON DELETE SET NULL,
  impact               jsonb,
  status               public.refund_status NOT NULL DEFAULT 'requested',
  approval_id          uuid,
  requested_by         uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  processed_by         uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  processed_at         timestamptz,
  gateway_ref          text,
  created_at           timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.cash_handovers (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  therapist_id     uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  branch_id        uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  business_date    date NOT NULL,
  amount_expected  bigint NOT NULL CHECK (amount_expected >= 0),
  amount_received  bigint,
  payment_ids      uuid[] NOT NULL DEFAULT '{}',
  status           public.handover_status NOT NULL DEFAULT 'carried',
  cashier_id       uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  note             text,
  handed_at        timestamptz,
  received_at      timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  CHECK (status <> 'received_with_diff' OR note IS NOT NULL)
);

CREATE TABLE sys.cash_closings (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  branch_id      uuid NOT NULL REFERENCES public.branches(id) ON DELETE CASCADE,
  business_date  date NOT NULL,
  expected       jsonb NOT NULL,
  counted_cash   bigint NOT NULL CHECK (counted_cash >= 0),
  difference     bigint NOT NULL,
  note           text,
  closed_by      uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  closed_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (branch_id, business_date),
  CHECK (difference = 0 OR note IS NOT NULL)
);

CREATE TABLE sys.gateway_settlements (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  gateway         public.payment_gateway NOT NULL,
  settlement_date date NOT NULL,
  gateway_ref     text NOT NULL,
  payment_id      uuid REFERENCES public.payments(id) ON DELETE SET NULL,
  gross           bigint NOT NULL,
  mdr             bigint NOT NULL DEFAULT 0,
  net             bigint NOT NULL,
  match_status    public.settle_status NOT NULL DEFAULT 'unsettled',
  checked_by      uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  checked_note    text,
  imported_at     timestamptz NOT NULL DEFAULT now(),
  UNIQUE (gateway, gateway_ref)
);

CREATE TABLE sys.commission_rules (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  scope           public.commission_scope NOT NULL,
  service_id      uuid REFERENCES public.services(id) ON DELETE CASCADE,
  staff_id        uuid REFERENCES public.staff(id) ON DELETE CASCADE,
  type            public.discount_type NOT NULL,
  value           bigint NOT NULL CHECK (value >= 0),
  effective_from  date NOT NULL,
  created_by      uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  CHECK (type <> 'percent' OR value <= 100)
);

CREATE TABLE sys.commissions (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  staff_id     uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  session_id   uuid REFERENCES public.sessions(id) ON DELETE SET NULL,
  invoice_id   uuid REFERENCES public.invoices(id) ON DELETE SET NULL,
  refund_id    uuid REFERENCES sys.refunds(id) ON DELETE SET NULL,
  period       date NOT NULL,
  amount       bigint NOT NULL,
  basis        jsonb,
  status       public.commission_status NOT NULL DEFAULT 'estimated',
  approved_by  uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  approved_at  timestamptz,
  paid_at      timestamptz,
  paid_note    text,
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.approvals (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  type          public.approval_type NOT NULL,
  branch_id     uuid REFERENCES public.branches(id) ON DELETE CASCADE,
  subject_type  text NOT NULL,
  subject_id    uuid NOT NULL,
  payload       jsonb NOT NULL DEFAULT '{}'::jsonb,
  requested_by  uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  status        public.approval_status NOT NULL DEFAULT 'pending',
  decided_by    uuid REFERENCES public.staff(id) ON DELETE SET NULL,
  decided_at    timestamptz,
  reason        text,
  created_at    timestamptz NOT NULL DEFAULT now(),
  CHECK (status <> 'rejected' OR reason IS NOT NULL)
);
ALTER TABLE sys.leave_requests ADD CONSTRAINT leave_approval_fk FOREIGN KEY (approval_id) REFERENCES sys.approvals(id) ON DELETE SET NULL;
ALTER TABLE sys.refunds ADD CONSTRAINT refund_approval_fk FOREIGN KEY (approval_id) REFERENCES sys.approvals(id) ON DELETE SET NULL;

CREATE TABLE sys.notifications (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  recipient_type  public.subject_type NOT NULL CHECK (recipient_type IN ('staff','patient')),
  recipient_id    uuid NOT NULL,
  type            text NOT NULL,
  title           text NOT NULL,
  body            text NOT NULL,
  deep_link       text,
  data            jsonb NOT NULL DEFAULT '{}'::jsonb,
  read_at         timestamptz,
  deleted_at      timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.notification_prefs (
  subject_type  public.subject_type NOT NULL,
  subject_id    uuid NOT NULL,
  type          text NOT NULL,
  enabled       boolean NOT NULL DEFAULT true,
  PRIMARY KEY (subject_type, subject_id, type)
);

CREATE TABLE sys.quiet_hours (
  subject_type  public.subject_type NOT NULL,
  subject_id    uuid NOT NULL,
  starts        time NOT NULL DEFAULT '21:00',
  ends          time NOT NULL DEFAULT '07:00',
  enabled       boolean NOT NULL DEFAULT false,
  PRIMARY KEY (subject_type, subject_id)
);

CREATE TABLE sys.announcements (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title       text NOT NULL,
  body        text NOT NULL,
  roles       public.staff_role[] NOT NULL,
  branch_ids  uuid[],
  send_at     timestamptz NOT NULL DEFAULT now(),
  sent_at     timestamptz,
  created_by  uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.message_outbox (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  channel       public.channel NOT NULL,
  recipient     text NOT NULL,
  template_key  text,
  variables     jsonb NOT NULL DEFAULT '{}'::jsonb,
  body          text,
  related_type  text,
  related_id    uuid,
  campaign_id   uuid,
  status        public.outbox_status NOT NULL DEFAULT 'queued',
  attempts      int NOT NULL DEFAULT 0,
  last_error    text,
  provider_ref  text,
  send_after    timestamptz NOT NULL DEFAULT now(),
  sent_at       timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sys.audit_logs (
  id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  at           timestamptz NOT NULL DEFAULT now(),
  actor_type   public.subject_type NOT NULL,
  actor_id     uuid,
  action       text NOT NULL,
  object_type  text NOT NULL,
  object_id    text,
  patient_id   uuid,
  branch_id    uuid,
  device_id    text,
  ip           inet,
  request_id   text,
  meta         jsonb NOT NULL DEFAULT '{}'::jsonb
);

CREATE TABLE sys.exports (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  requested_by      uuid NOT NULL REFERENCES public.staff(id) ON DELETE CASCADE,
  report            text NOT NULL,
  params            jsonb NOT NULL,
  format            text NOT NULL CHECK (format IN ('pdf','xlsx')),
  include_contacts  boolean NOT NULL DEFAULT false,
  reason            text,
  status            public.export_status NOT NULL DEFAULT 'queued',
  file_path         text,
  created_at        timestamptz NOT NULL DEFAULT now(),
  finished_at       timestamptz,
  CHECK (NOT include_contacts OR reason IS NOT NULL)
);

CREATE TABLE sys.idempotency_keys (
  key            text NOT NULL,
  subject_id     uuid NOT NULL,
  method         text NOT NULL,
  path           text NOT NULL,
  request_hash   text NOT NULL,
  status_code    int,
  response_body  jsonb,
  created_at     timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (subject_id, key)
);

CREATE TABLE sys.referrals (
  id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  referrer_patient_id  uuid NOT NULL REFERENCES public.patients(id) ON DELETE CASCADE,
  referee_patient_id   uuid NOT NULL UNIQUE REFERENCES public.patients(id) ON DELETE CASCADE,
  status               text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','rewarded','void')),
  rewarded_at          timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  CHECK (referrer_patient_id <> referee_patient_id)
);

-- View pendukung di schema `sys`
CREATE VIEW sys.v_points_balance AS
  SELECT patient_id, coalesce(sum(delta),0)::int AS balance
  FROM sys.points_ledger
  WHERE expires_at IS NULL OR expires_at > now() OR delta < 0
  GROUP BY patient_id;

CREATE VIEW sys.v_patient_last_visit AS
  SELECT patient_id, max(scheduled_start) AS last_visit_at
  FROM public.sessions WHERE status = 'completed'
  GROUP BY patient_id;

-- Trigger updated_at & version
DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['branches','staff','patients','services','sessions','session_records','invoices'] LOOP
    EXECUTE format('CREATE TRIGGER %I_touch BEFORE UPDATE ON public.%I FOR EACH ROW EXECUTE FUNCTION public.touch_row()', t, t);
  END LOOP;
END $$;

CREATE TRIGGER packages_touch BEFORE UPDATE ON sys.packages FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER payments_touch BEFORE UPDATE ON public.payments FOR EACH ROW EXECUTE FUNCTION public.touch_updated_at();


-- ============================================================================
-- BAGIAN 3: SEED DATA MASTER AWAL (CABANG, RUANG, LAYANAN, STAF, KONFIGURASI)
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
  ('5b9a6393-c3a9-4214-bcfe-8525c119ee46', 'MAL', 'One Lotus Malang', 'Malang 65158, Jawa Timur', -7.9666, 112.6326, 'Asia/Jakarta',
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
