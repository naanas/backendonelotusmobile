-- ============================================================================
-- ONE LOTUS — SKEMA DATABASE (PostgreSQL / Supabase)
-- ============================================================================
-- Semua tabel di schema `public`. Hanya tabel untuk alur booking & pembayaran pasien (termasuk paket & home visit), menu Klinik staf, multi-cabang,
-- dan dipakai backend untuk aplikasi mobile
-- (onelotusmobile), website (formulir booking onelotusweb), webhook pembayaran/WA & job terjadwal.
-- Sumber untuk `sqlc generate` (sqlc.yaml). Data awal pengembangan: db/seed.sql.
-- Di Supabase: semua tabel RLS aktif tanpa policy + akses anon/authenticated dicabut
-- (backend terhubung langsung sebagai role postgres, bukan lewat Data API).
-- ============================================================================
CREATE EXTENSION IF NOT EXISTS citext WITH SCHEMA extensions;
CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA extensions;
CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA extensions;
CREATE TYPE public.approval_status AS ENUM (
    'pending',
    'approved',
    'rejected'
);
CREATE TYPE public.approval_type AS ENUM (
    'leave',
    'refund',
    'manual_discount',
    'commission',
    'password_reset',
    'cash_difference',
    'exercise_proposal',
    'transfer_verification'
);
CREATE TYPE public.attachment_kind AS ENUM (
    'xray',
    'photo',
    'voice',
    'document',
    'video',
    'transfer_proof'
);
CREATE TYPE public.attachment_owner AS ENUM (
    'session',
    'patient',
    'intake',
    'payment',
    'home_visit',
    'exercise',
    'refund'
);
CREATE TYPE public.body_mode AS ENUM (
    'treated',
    'calming'
);
CREATE TYPE public.body_side AS ENUM (
    'l',
    'r',
    'c'
);
CREATE TYPE public.booking_source AS ENUM (
    'patient_app',
    'website',
    'staff'
);
CREATE TYPE public.booking_status AS ENUM (
    'pending',
    'accepted',
    'proposed',
    'rejected',
    'expired',
    'cancelled'
);
CREATE TYPE public.channel AS ENUM (
    'whatsapp',
    'push',
    'sms',
    'email'
);
CREATE TYPE public.collect_location AS ENUM (
    'clinic',
    'home_visit',
    'online'
);
CREATE TYPE public.commission_scope AS ENUM (
    'service',
    'home_visit',
    'extra_point'
);
CREATE TYPE public.commission_status AS ENUM (
    'estimated',
    'approved',
    'paid'
);
CREATE TYPE public.deletion_status AS ENUM (
    'requested',
    'processing',
    'done',
    'rejected'
);
CREATE TYPE public.discount_type AS ENUM (
    'percent',
    'amount'
);
CREATE TYPE public.duration_unit AS ENUM (
    'day',
    'week',
    'month',
    'year'
);
CREATE TYPE public.export_status AS ENUM (
    'queued',
    'processing',
    'ready',
    'failed'
);
CREATE TYPE public.gender AS ENUM (
    'male',
    'female'
);
CREATE TYPE public.handover_status AS ENUM (
    'carried',
    'handed_over',
    'received',
    'received_with_diff'
);
CREATE TYPE public.injury_cause AS ENUM (
    'sport',
    'fall',
    'work',
    'accident',
    'other'
);
CREATE TYPE public.intake_status AS ENUM (
    'new',
    'processed',
    'merged',
    'rejected'
);
CREATE TYPE public.invoice_kind AS ENUM (
    'session',
    'package',
    'booking_dp',
    'manual'
);
CREATE TYPE public.invoice_status AS ENUM (
    'draft',
    'unpaid',
    'awaiting_payment',
    'partially_paid',
    'paid',
    'cancelled',
    'partially_refunded',
    'refunded'
);
CREATE TYPE public.item_kind AS ENUM (
    'service',
    'extra_point',
    'injury_surcharge',
    'transport',
    'package',
    'adjustment'
);
CREATE TYPE public.leave_status AS ENUM (
    'pending',
    'approved',
    'rejected',
    'cancelled'
);
CREATE TYPE public.location_type AS ENUM (
    'clinic',
    'home_visit'
);
CREATE TYPE public.outbox_status AS ENUM (
    'queued',
    'sending',
    'sent',
    'failed',
    'cancelled'
);
CREATE TYPE public.ownership_status AS ENUM (
    'pending_payment',
    'active',
    'exhausted',
    'expired',
    'refunded'
);
CREATE TYPE public.payment_gateway AS ENUM (
    'tripay'
);
CREATE TYPE public.payment_method AS ENUM (
    'cash',
    'qris',
    'va',
    'transfer_manual',
    'package',
    'points',
    'payment_link',
    'ewallet'
);
CREATE TYPE public.payment_status AS ENUM (
    'pending',
    'succeeded',
    'failed',
    'expired',
    'awaiting_verification',
    'rejected',
    'cancelled'
);
CREATE TYPE public.points_reason AS ENUM (
    'earn',
    'redeem',
    'redeem_reversal',
    'refund_reversal',
    'expire',
    'referral',
    'adjust'
);
CREATE TYPE public.program_status AS ENUM (
    'active',
    'ended',
    'cancelled'
);
CREATE TYPE public.record_status AS ENUM (
    'active',
    'inactive'
);
CREATE TYPE public.refund_kind AS ENUM (
    'full',
    'partial'
);
CREATE TYPE public.refund_status AS ENUM (
    'requested',
    'approved',
    'rejected',
    'processed'
);
CREATE TYPE public.session_status AS ENUM (
    'pending_confirmation',
    'scheduled',
    'arrived',
    'in_progress',
    'completed',
    'cancelled',
    'no_show'
);
CREATE TYPE public.settle_status AS ENUM (
    'matched',
    'mismatch',
    'unsettled',
    'checked'
);
CREATE TYPE public.staff_role AS ENUM (
    'owner',
    'admin',
    'therapist',
    'cashier'
);
CREATE TYPE public.subject_type AS ENUM (
    'staff',
    'patient',
    'system',
    'public'
);
CREATE TYPE public.template_kind AS ENUM (
    'treatment',
    'analysis_quick',
    'conclusion_quick',
    'equipment_checklist',
    'wa_message'
);
CREATE TYPE public.upload_status AS ENUM (
    'pending',
    'uploaded',
    'failed'
);
CREATE FUNCTION public.audit_logs_immutable() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
begin
  raise exception 'audit_logs bersifat append-only';
end $$;
CREATE FUNCTION public.normalize_phone(p text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT CASE
        WHEN d = '' THEN NULL
        WHEN d LIKE '0%' THEN '62' || substr(d, 2)
        WHEN d LIKE '8%' THEN '62' || d
        ELSE d
    END
    FROM (SELECT regexp_replace(coalesce(p, ''), '\D', '', 'g') AS d) x
$$;
CREATE FUNCTION public.touch_row() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  NEW.updated_at := now();
  IF TG_OP = 'UPDATE' THEN
    NEW.version := OLD.version + 1;
  END IF;
  RETURN NEW;
END $$;
CREATE FUNCTION public.touch_updated_at() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$;
CREATE TABLE public.app_config (
    key text NOT NULL,
    value jsonb NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    updated_by uuid
);
CREATE TABLE public.auth_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    subject_type public.subject_type NOT NULL,
    subject_id uuid NOT NULL,
    refresh_token_hash text NOT NULL,
    previous_refresh_hash text,
    device_id text NOT NULL,
    device_name text,
    platform text,
    app_version text,
    push_token text,
    created_at timestamptz DEFAULT now() NOT NULL,
    last_used_at timestamptz DEFAULT now() NOT NULL,
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CONSTRAINT auth_sessions_platform_check CHECK ((platform = ANY (ARRAY['android'::text, 'ios'::text, 'web'::text]))),
    CONSTRAINT auth_sessions_subject_type_check CHECK ((subject_type = ANY (ARRAY['staff'::public.subject_type, 'patient'::public.subject_type])))
);
CREATE TABLE public.bookings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    source public.booking_source NOT NULL,
    branch_id uuid NOT NULL,
    patient_id uuid,
    guest jsonb,
    service_id uuid NOT NULL,
    location_type public.location_type DEFAULT 'clinic'::public.location_type NOT NULL,
    address jsonb,
    preferred_staff_id uuid,
    requested_start timestamptz NOT NULL,
    proposed_start timestamptz,
    note text,
    status public.booking_status DEFAULT 'pending'::public.booking_status NOT NULL,
    reject_reason text,
    dp_invoice_id uuid,
    session_id uuid,
    responded_by uuid,
    responded_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    intake jsonb,
    approved_at timestamptz,
    approved_by uuid,
    CONSTRAINT bookings_check CHECK (((patient_id IS NOT NULL) OR (guest IS NOT NULL)))
);
CREATE TABLE public.branches (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    code text NOT NULL,
    name text NOT NULL,
    address text NOT NULL,
    lat double precision NOT NULL,
    lng double precision NOT NULL,
    phone_wa text,
    timezone text DEFAULT 'Asia/Jakarta'::text NOT NULL,
    opening_hours jsonb DEFAULT '{}'::jsonb NOT NULL,
    checkin_radius_m integer DEFAULT 200 NOT NULL,
    transport_rate_per_km bigint DEFAULT 0 NOT NULL,
    home_visit_max_km numeric(6,2),
    is_active boolean DEFAULT true NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    CONSTRAINT branches_checkin_radius_m_check CHECK (((checkin_radius_m >= 50) AND (checkin_radius_m <= 1000))),
    CONSTRAINT branches_code_check CHECK ((code ~ '^[A-Z]{2,5}$'::text)),
    CONSTRAINT branches_transport_rate_per_km_check CHECK ((transport_rate_per_km >= 0))
);
CREATE TABLE public.consents (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    patient_id uuid NOT NULL,
    policy_version text NOT NULL,
    health_data boolean NOT NULL,
    reminders boolean NOT NULL,
    promo boolean DEFAULT false NOT NULL,
    source text NOT NULL,
    accepted_at timestamptz DEFAULT now() NOT NULL,
    ip inet,
    user_agent text,
    CONSTRAINT consents_source_check CHECK ((source = ANY (ARRAY['intake_web'::text, 'patient_app'::text, 'staff_form'::text, 'legacy'::text])))
);
CREATE TABLE public.invoices (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    number text,
    branch_id uuid NOT NULL,
    patient_id uuid NOT NULL,
    session_id uuid,
    kind public.invoice_kind NOT NULL,
    status public.invoice_status DEFAULT 'draft'::public.invoice_status NOT NULL,
    subtotal bigint DEFAULT 0 NOT NULL,
    member_discount bigint DEFAULT 0 NOT NULL,
    voucher_id uuid,
    voucher_discount bigint DEFAULT 0 NOT NULL,
    manual_discount bigint DEFAULT 0 NOT NULL,
    manual_discount_reason text,
    manual_discount_status text DEFAULT 'none'::text,
    points_used integer DEFAULT 0 NOT NULL,
    points_discount bigint DEFAULT 0 NOT NULL,
    total bigint DEFAULT 0 NOT NULL,
    paid_amount bigint DEFAULT 0 NOT NULL,
    refunded_amount bigint DEFAULT 0 NOT NULL,
    balance bigint GENERATED ALWAYS AS (GREATEST((total - paid_amount), (0)::bigint)) STORED,
    issued_at timestamptz,
    issued_by uuid,
    paid_at timestamptz,
    cancelled_at timestamptz,
    cancel_reason text,
    business_date date,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    CONSTRAINT invoices_check CHECK (((status <> 'cancelled'::public.invoice_status) OR (cancel_reason IS NOT NULL))),
    CONSTRAINT invoices_manual_discount_check CHECK ((manual_discount >= 0)),
    CONSTRAINT invoices_manual_discount_status_check CHECK ((manual_discount_status = ANY (ARRAY['none'::text, 'pending_approval'::text, 'approved'::text, 'rejected'::text]))),
    CONSTRAINT invoices_member_discount_check CHECK ((member_discount >= 0)),
    CONSTRAINT invoices_paid_amount_check CHECK ((paid_amount >= 0)),
    CONSTRAINT invoices_points_discount_check CHECK ((points_discount >= 0)),
    CONSTRAINT invoices_points_used_check CHECK ((points_used >= 0)),
    CONSTRAINT invoices_refunded_amount_check CHECK ((refunded_amount >= 0)),
    CONSTRAINT invoices_subtotal_check CHECK ((subtotal >= 0)),
    CONSTRAINT invoices_total_check CHECK ((total >= 0)),
    CONSTRAINT invoices_voucher_discount_check CHECK ((voucher_discount >= 0))
);
CREATE TABLE public.pemeriksaan (
    id bigint NOT NULL,
    patient_id uuid NOT NULL,
    record_date date,
    complaint text,
    cause text,
    injury_duration text,
    analysis text,
    treatment text,
    area text,
    calming_area text,
    conclusion text,
    therapist_name text,
    xray_url text,
    created_at timestamptz DEFAULT now() NOT NULL,
    created_by uuid,
    updated_at timestamptz DEFAULT now() NOT NULL,
    booking_id uuid,
    session_id uuid,
    therapist_name_asli text,
    legacy_id bigint
);
-- Terapis (akun staf) yang menangani tiap pemeriksaan; bisa lebih dari satu.
CREATE TABLE public.pemeriksaan_terapis (
    pemeriksaan_id bigint NOT NULL,
    staff_id uuid NOT NULL
);
CREATE SEQUENCE public.legacy_records_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.legacy_records_id_seq OWNED BY public.pemeriksaan.id;
CREATE TABLE public.otp_codes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    phone text NOT NULL,
    purpose text NOT NULL,
    code_hash text NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT otp_codes_purpose_check CHECK ((purpose = ANY (ARRAY['register'::text, 'reset_password'::text, 'change_phone'::text, 'delete_account'::text])))
);
CREATE TABLE public.patient_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    phone text NOT NULL,
    patient_id uuid,
    link_failed_attempts integer DEFAULT 0 NOT NULL,
    password_hash text,
    failed_login_count integer DEFAULT 0 NOT NULL,
    locked_until timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    last_login_at timestamptz,
    deleted_at timestamptz,
    CONSTRAINT patient_accounts_phone_check CHECK ((phone ~ '^\+62[0-9]{8,13}$'::text))
);
CREATE TABLE public.patient_addresses (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    patient_id uuid NOT NULL,
    label text DEFAULT 'Rumah'::text NOT NULL,
    address text NOT NULL,
    lat double precision NOT NULL,
    lng double precision NOT NULL,
    landmark text,
    is_default boolean DEFAULT false NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE TABLE public.patients (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    number integer,
    legacy_id bigint,
    name text NOT NULL,
    birth_date date,
    birth_place text,
    gender public.gender NOT NULL,
    phone text,
    phone_last4 text GENERATED ALWAYS AS ("right"(phone, 4)) STORED,
    address text,
    address_lat double precision,
    address_lng double precision,
    emergency_contact jsonb,
    height_cm smallint,
    weight_kg numeric(5,1),
    occupation text,
    hobby text,
    referral_source text,
    referral_code text,
    home_branch_id uuid,
    medical_alert text,
    promo_opt_in boolean DEFAULT false NOT NULL,
    is_archived boolean DEFAULT false NOT NULL,
    archived_at timestamptz,
    archived_by uuid,
    merged_into_id uuid,
    created_by uuid,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    religion text,
    CONSTRAINT patients_birth_date_check CHECK (((birth_date <= CURRENT_DATE) AND (birth_date > (CURRENT_DATE - '120 years'::interval)))),
    CONSTRAINT patients_check CHECK (((legacy_id IS NOT NULL) OR ((length(name) >= 2) AND (length(name) <= 100)))),
    CONSTRAINT patients_check1 CHECK (((legacy_id IS NOT NULL) OR (birth_date IS NOT NULL))),
    CONSTRAINT patients_height_cm_check CHECK (((height_cm >= 50) AND (height_cm <= 250))),
    CONSTRAINT patients_phone_check CHECK ((phone ~ '^\+62[0-9]{8,13}$'::text)),
    CONSTRAINT patients_weight_kg_check CHECK (((weight_kg >= (2)::numeric) AND (weight_kg <= (300)::numeric)))
);
CREATE TABLE public.payments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    invoice_id uuid NOT NULL,
    method public.payment_method NOT NULL,
    amount bigint NOT NULL,
    status public.payment_status DEFAULT 'pending'::public.payment_status NOT NULL,
    cash_received bigint,
    change_given bigint,
    package_ownership_id uuid,
    points_used integer,
    gateway public.payment_gateway,
    gateway_ref text,
    gateway_payload jsonb,
    qr_string text,
    va_bank text,
    va_number text,
    payment_url text,
    expires_at timestamptz,
    bank_name text,
    proof_attachment_id uuid,
    verified_by uuid,
    verified_at timestamptz,
    reject_reason text,
    collected_by uuid,
    collected_at_location public.collect_location DEFAULT 'clinic'::public.collect_location NOT NULL,
    paid_at timestamptz,
    offline_created_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT payments_amount_check CHECK ((amount > 0))
);
CREATE SEQUENCE public.pemeriksaan_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;
ALTER SEQUENCE public.pemeriksaan_id_seq OWNED BY public.pemeriksaan.id;
CREATE TABLE public.rooms (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    branch_id uuid NOT NULL,
    name text NOT NULL,
    capacity integer DEFAULT 1 NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    CONSTRAINT rooms_capacity_check CHECK ((capacity >= 1))
);
CREATE TABLE public.service_branches (
    service_id uuid NOT NULL,
    branch_id uuid NOT NULL
);
CREATE TABLE public.services (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    category text,
    duration_min integer NOT NULL,
    price bigint NOT NULL,
    price_per_extra_point bigint DEFAULT 0 NOT NULL,
    injury_surcharge bigint DEFAULT 0 NOT NULL,
    member_price bigint,
    home_visit_allowed boolean DEFAULT false NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    CONSTRAINT services_duration_min_check CHECK (((duration_min > 0) AND ((duration_min % 15) = 0))),
    CONSTRAINT services_injury_surcharge_check CHECK ((injury_surcharge >= 0)),
    CONSTRAINT services_member_price_check CHECK ((member_price >= 0)),
    CONSTRAINT services_price_check CHECK ((price >= 0)),
    CONSTRAINT services_price_per_extra_point_check CHECK ((price_per_extra_point >= 0))
);
CREATE TABLE public.sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    branch_id uuid NOT NULL,
    patient_id uuid NOT NULL,
    service_id uuid NOT NULL,
    therapist_id uuid,
    room_id uuid,
    location_type public.location_type DEFAULT 'clinic'::public.location_type NOT NULL,
    address jsonb,
    scheduled_start timestamptz NOT NULL,
    scheduled_end timestamptz NOT NULL,
    status public.session_status DEFAULT 'scheduled'::public.session_status NOT NULL,
    status_reason text,
    is_walk_in boolean DEFAULT false NOT NULL,
    booking_id uuid,
    rescheduled_from_id uuid,
    needs_action boolean DEFAULT false NOT NULL,
    arrived_at timestamptz,
    started_at timestamptz,
    ended_at timestamptz,
    price_snapshot jsonb,
    created_by uuid,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    CONSTRAINT sessions_check CHECK ((scheduled_end > scheduled_start))
);
CREATE TABLE public.staff (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    legacy_user_id bigint,
    name text NOT NULL,
    username citext NOT NULL,
    password_hash text NOT NULL,
    must_change_password boolean DEFAULT true NOT NULL,
    phone text,
    photo_path text,
    status public.record_status DEFAULT 'active'::public.record_status NOT NULL,
    failed_login_count integer DEFAULT 0 NOT NULL,
    locked_until timestamptz,
    password_changed_at timestamptz,
    last_login_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    remember_token varchar(100),
    CONSTRAINT staff_name_check CHECK (((length(name) >= 2) AND (length(name) <= 100))),
    CONSTRAINT staff_username_check CHECK ((username ~ '^[a-z0-9.]{4,30}$'::citext))
);
CREATE TABLE public.staff_roles (
    staff_id uuid NOT NULL,
    branch_id uuid NOT NULL,
    role public.staff_role NOT NULL,
    CONSTRAINT staff_roles_admin_terapis CHECK ((role = ANY (ARRAY['admin'::public.staff_role, 'therapist'::public.staff_role])))
);
CREATE TABLE public.approvals (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    type public.approval_type NOT NULL,
    branch_id uuid,
    subject_type text NOT NULL,
    subject_id uuid NOT NULL,
    payload jsonb DEFAULT '{}'::jsonb NOT NULL,
    requested_by uuid,
    status public.approval_status DEFAULT 'pending'::public.approval_status NOT NULL,
    decided_by uuid,
    decided_at timestamptz,
    reason text,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT approvals_check CHECK (((status <> 'rejected'::public.approval_status) OR (reason IS NOT NULL)))
);
CREATE TABLE public.attachments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    owner_type public.attachment_owner NOT NULL,
    owner_id uuid NOT NULL,
    kind public.attachment_kind NOT NULL,
    storage_path text NOT NULL,
    mime text NOT NULL,
    size_bytes bigint NOT NULL,
    duration_sec integer,
    status public.upload_status DEFAULT 'pending'::public.upload_status NOT NULL,
    uploaded_by_type public.subject_type NOT NULL,
    uploaded_by uuid,
    created_at timestamptz DEFAULT now() NOT NULL,
    uploaded_at timestamptz,
    CONSTRAINT attachments_size_bytes_check CHECK ((size_bytes > 0))
);
CREATE TABLE public.audit_logs (
    id bigint NOT NULL,
    at timestamptz DEFAULT now() NOT NULL,
    actor_type public.subject_type NOT NULL,
    actor_id uuid,
    action text NOT NULL,
    object_type text NOT NULL,
    object_id text,
    patient_id uuid,
    branch_id uuid,
    device_id text,
    ip inet,
    request_id text,
    meta jsonb DEFAULT '{}'::jsonb NOT NULL
);
ALTER TABLE public.audit_logs ALTER COLUMN id ADD GENERATED ALWAYS AS IDENTITY (
    SEQUENCE NAME public.audit_logs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);
CREATE TABLE public.availability_blocks (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    staff_id uuid NOT NULL,
    branch_id uuid NOT NULL,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    rrule text,
    reason text,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT availability_blocks_check CHECK ((ends_at > starts_at))
);
CREATE TABLE public.home_visits (
    session_id uuid NOT NULL,
    checkin_at timestamptz,
    checkin_lat double precision,
    checkin_lng double precision,
    checkin_accuracy_m real,
    checkin_distance_m real,
    checkin_manual_reason text,
    checkout_at timestamptz,
    distance_km numeric(6,2),
    transport_fee bigint DEFAULT 0 NOT NULL,
    cancelled_on_site boolean DEFAULT false NOT NULL,
    cancel_reason text,
    checklist jsonb DEFAULT '[]'::jsonb NOT NULL
);
CREATE TABLE public.idempotency_keys (
    key text NOT NULL,
    subject_id uuid NOT NULL,
    method text NOT NULL,
    path text NOT NULL,
    request_hash text NOT NULL,
    status_code integer,
    response_body jsonb,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE TABLE public.invoice_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    invoice_id uuid NOT NULL,
    kind public.item_kind NOT NULL,
    service_id uuid,
    package_id uuid,
    description text NOT NULL,
    qty integer DEFAULT 1 NOT NULL,
    unit_price bigint NOT NULL,
    amount bigint NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    CONSTRAINT invoice_items_check CHECK ((amount = (qty * unit_price))),
    CONSTRAINT invoice_items_qty_check CHECK ((qty >= 1))
);
CREATE TABLE public.leave_requests (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    staff_id uuid NOT NULL,
    starts_at timestamptz NOT NULL,
    ends_at timestamptz NOT NULL,
    all_day boolean DEFAULT true NOT NULL,
    reason_code text NOT NULL,
    note text,
    status public.leave_status DEFAULT 'pending'::public.leave_status NOT NULL,
    approval_id uuid,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT leave_requests_check CHECK ((ends_at > starts_at))
);
CREATE TABLE public.message_outbox (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    channel public.channel NOT NULL,
    recipient text NOT NULL,
    template_key text,
    variables jsonb DEFAULT '{}'::jsonb NOT NULL,
    body text,
    related_type text,
    related_id uuid,
    campaign_id uuid,
    status public.outbox_status DEFAULT 'queued'::public.outbox_status NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    last_error text,
    provider_ref text,
    send_after timestamptz DEFAULT now() NOT NULL,
    sent_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE TABLE public.notification_prefs (
    subject_type public.subject_type NOT NULL,
    subject_id uuid NOT NULL,
    type text NOT NULL,
    enabled boolean DEFAULT true NOT NULL
);
CREATE TABLE public.notifications (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    recipient_type public.subject_type NOT NULL,
    recipient_id uuid NOT NULL,
    type text NOT NULL,
    title text NOT NULL,
    body text NOT NULL,
    deep_link text,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    read_at timestamptz,
    deleted_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT notifications_recipient_type_check CHECK ((recipient_type = ANY (ARRAY['staff'::public.subject_type, 'patient'::public.subject_type])))
);
CREATE TABLE public.package_branches (
    package_id uuid NOT NULL,
    branch_id uuid NOT NULL
);
CREATE TABLE public.package_ownerships (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    patient_id uuid NOT NULL,
    package_id uuid NOT NULL,
    branch_id uuid NOT NULL,
    invoice_id uuid,
    sessions_total integer NOT NULL,
    sessions_used integer DEFAULT 0 NOT NULL,
    starts_on date NOT NULL,
    expires_on date NOT NULL,
    status public.ownership_status DEFAULT 'pending_payment'::public.ownership_status NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT package_ownerships_check CHECK ((expires_on >= starts_on)),
    CONSTRAINT package_ownerships_check1 CHECK ((sessions_used <= sessions_total)),
    CONSTRAINT package_ownerships_sessions_total_check CHECK ((sessions_total >= 1)),
    CONSTRAINT package_ownerships_sessions_used_check CHECK ((sessions_used >= 0))
);
CREATE TABLE public.package_services (
    package_id uuid NOT NULL,
    service_id uuid NOT NULL
);
CREATE TABLE public.package_usages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    package_ownership_id uuid NOT NULL,
    session_id uuid,
    payment_id uuid,
    used_at timestamptz DEFAULT now() NOT NULL,
    reversed_at timestamptz
);
CREATE TABLE public.packages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    session_count integer NOT NULL,
    valid_days integer NOT NULL,
    price bigint NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    CONSTRAINT packages_price_check CHECK ((price >= 0)),
    CONSTRAINT packages_session_count_check CHECK ((session_count >= 1)),
    CONSTRAINT packages_valid_days_check CHECK ((valid_days >= 1))
);
CREATE TABLE public.quiet_hours (
    subject_type public.subject_type NOT NULL,
    subject_id uuid NOT NULL,
    starts time DEFAULT '21:00:00'::time NOT NULL,
    ends time DEFAULT '07:00:00'::time NOT NULL,
    enabled boolean DEFAULT false NOT NULL
);
CREATE TABLE public.receipt_counters (
    branch_id uuid NOT NULL,
    last_value integer DEFAULT 0 NOT NULL
);
CREATE TABLE public.receipts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    invoice_id uuid NOT NULL,
    branch_id uuid NOT NULL,
    number text NOT NULL,
    issued_at timestamptz DEFAULT now() NOT NULL,
    snapshot jsonb NOT NULL,
    pdf_path text,
    last_sent_at timestamptz
);
CREATE TABLE public.templates (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    kind public.template_kind NOT NULL,
    service_id uuid,
    key text NOT NULL,
    title text NOT NULL,
    content jsonb NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL
);
ALTER TABLE ONLY public.pemeriksaan ALTER COLUMN id SET DEFAULT nextval('public.pemeriksaan_id_seq'::regclass);
ALTER TABLE ONLY public.app_config
    ADD CONSTRAINT app_config_pkey PRIMARY KEY (key);
ALTER TABLE ONLY public.auth_sessions
    ADD CONSTRAINT auth_sessions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.auth_sessions
    ADD CONSTRAINT auth_sessions_refresh_token_hash_key UNIQUE (refresh_token_hash);
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.branches
    ADD CONSTRAINT branches_code_key UNIQUE (code);
ALTER TABLE ONLY public.branches
    ADD CONSTRAINT branches_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.consents
    ADD CONSTRAINT consents_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_number_key UNIQUE (number);
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_session_id_key UNIQUE (session_id);
ALTER TABLE ONLY public.otp_codes
    ADD CONSTRAINT otp_codes_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.patient_accounts
    ADD CONSTRAINT patient_accounts_patient_id_key UNIQUE (patient_id);
ALTER TABLE ONLY public.patient_accounts
    ADD CONSTRAINT patient_accounts_phone_key UNIQUE (phone);
ALTER TABLE ONLY public.patient_accounts
    ADD CONSTRAINT patient_accounts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.patient_addresses
    ADD CONSTRAINT patient_addresses_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_legacy_id_key UNIQUE (legacy_id);
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_referral_code_key UNIQUE (referral_code);
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_gateway_gateway_ref_key UNIQUE (gateway, gateway_ref);
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.pemeriksaan
    ADD CONSTRAINT pemeriksaan_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.rooms
    ADD CONSTRAINT rooms_branch_id_name_key UNIQUE (branch_id, name);
ALTER TABLE ONLY public.rooms
    ADD CONSTRAINT rooms_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.service_branches
    ADD CONSTRAINT service_branches_pkey PRIMARY KEY (service_id, branch_id);
ALTER TABLE ONLY public.services
    ADD CONSTRAINT services_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.staff
    ADD CONSTRAINT staff_legacy_user_id_key UNIQUE (legacy_user_id);
ALTER TABLE ONLY public.staff
    ADD CONSTRAINT staff_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.staff_roles
    ADD CONSTRAINT staff_roles_pkey PRIMARY KEY (staff_id, branch_id, role);
ALTER TABLE ONLY public.staff
    ADD CONSTRAINT staff_username_key UNIQUE (username);
ALTER TABLE ONLY public.approvals
    ADD CONSTRAINT approvals_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.attachments
    ADD CONSTRAINT attachments_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.attachments
    ADD CONSTRAINT attachments_storage_path_key UNIQUE (storage_path);
ALTER TABLE ONLY public.audit_logs
    ADD CONSTRAINT audit_logs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.availability_blocks
    ADD CONSTRAINT availability_blocks_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.home_visits
    ADD CONSTRAINT home_visits_pkey PRIMARY KEY (session_id);
ALTER TABLE ONLY public.idempotency_keys
    ADD CONSTRAINT idempotency_keys_pkey PRIMARY KEY (subject_id, key);
ALTER TABLE ONLY public.invoice_items
    ADD CONSTRAINT invoice_items_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.leave_requests
    ADD CONSTRAINT leave_requests_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.message_outbox
    ADD CONSTRAINT message_outbox_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.notification_prefs
    ADD CONSTRAINT notification_prefs_pkey PRIMARY KEY (subject_type, subject_id, type);
ALTER TABLE ONLY public.notifications
    ADD CONSTRAINT notifications_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.package_branches
    ADD CONSTRAINT package_branches_pkey PRIMARY KEY (package_id, branch_id);
ALTER TABLE ONLY public.package_ownerships
    ADD CONSTRAINT package_ownerships_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.package_services
    ADD CONSTRAINT package_services_pkey PRIMARY KEY (package_id, service_id);
ALTER TABLE ONLY public.package_usages
    ADD CONSTRAINT package_usages_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.packages
    ADD CONSTRAINT packages_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.quiet_hours
    ADD CONSTRAINT quiet_hours_pkey PRIMARY KEY (subject_type, subject_id);
ALTER TABLE ONLY public.receipt_counters
    ADD CONSTRAINT receipt_counters_pkey PRIMARY KEY (branch_id);
ALTER TABLE ONLY public.receipts
    ADD CONSTRAINT receipts_number_key UNIQUE (number);
ALTER TABLE ONLY public.receipts
    ADD CONSTRAINT receipts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY public.templates
    ADD CONSTRAINT templates_kind_key_service_id_key UNIQUE (kind, key, service_id);
ALTER TABLE ONLY public.templates
    ADD CONSTRAINT templates_pkey PRIMARY KEY (id);
CREATE INDEX auth_sessions_previous_refresh_hash_idx ON public.auth_sessions USING btree (previous_refresh_hash) WHERE (previous_refresh_hash IS NOT NULL);
CREATE INDEX auth_sessions_subject_type_subject_id_idx ON public.auth_sessions USING btree (subject_type, subject_id) WHERE (revoked_at IS NULL);
CREATE INDEX bookings_branch_id_status_requested_start_idx ON public.bookings USING btree (branch_id, status, requested_start);
CREATE INDEX bookings_formulir_idx ON public.bookings USING btree (created_at DESC) WHERE (approved_at IS NULL);
CREATE INDEX consents_patient_id_accepted_at_idx ON public.consents USING btree (patient_id, accepted_at DESC);
CREATE INDEX invoices_branch_id_status_created_at_idx ON public.invoices USING btree (branch_id, status, created_at DESC);
CREATE INDEX invoices_patient_id_created_at_idx ON public.invoices USING btree (patient_id, created_at DESC);
CREATE INDEX legacy_records_patient_idx ON public.pemeriksaan USING btree (patient_id, record_date DESC);
CREATE INDEX legacy_records_record_date_idx ON public.pemeriksaan USING btree (record_date);
CREATE INDEX otp_codes_phone_created_at_idx ON public.otp_codes USING btree (phone, created_at DESC);
CREATE INDEX patients_birth_date_lower_idx ON public.patients USING btree (birth_date, lower(name));
CREATE INDEX patients_name_trgm_idx ON public.patients USING gin (name gin_trgm_ops);
CREATE INDEX patients_phone_idx ON public.patients USING btree (phone);
CREATE INDEX payments_invoice_id_idx ON public.payments USING btree (invoice_id);
CREATE UNIQUE INDEX payments_one_pending_gateway ON public.payments USING btree (invoice_id) WHERE ((status = 'pending'::public.payment_status) AND (method = ANY (ARRAY['qris'::public.payment_method, 'va'::public.payment_method, 'payment_link'::public.payment_method, 'ewallet'::public.payment_method])));
CREATE INDEX payments_status_expires_at_idx ON public.payments USING btree (status, expires_at) WHERE (status = ANY (ARRAY['pending'::public.payment_status, 'awaiting_verification'::public.payment_status]));
CREATE INDEX pemeriksaan_date_idx ON public.pemeriksaan USING btree (record_date);
CREATE INDEX pemeriksaan_patient_idx ON public.pemeriksaan USING btree (patient_id, record_date DESC);
CREATE INDEX sessions_branch_id_scheduled_start_idx ON public.sessions USING btree (branch_id, scheduled_start);
CREATE INDEX sessions_therapist_id_scheduled_start_idx ON public.sessions USING btree (therapist_id, scheduled_start);
CREATE INDEX pemeriksaan_session_id_idx ON public.pemeriksaan USING btree (session_id) WHERE (session_id IS NOT NULL);
CREATE INDEX pemeriksaan_booking_id_idx ON public.pemeriksaan USING btree (booking_id) WHERE (booking_id IS NOT NULL);
CREATE UNIQUE INDEX pemeriksaan_legacy_id_key ON public.pemeriksaan USING btree (legacy_id);

CREATE INDEX pemeriksaan_terapis_staff_id_idx ON public.pemeriksaan_terapis USING btree (staff_id);
ALTER TABLE ONLY public.pemeriksaan_terapis
    ADD CONSTRAINT pemeriksaan_terapis_pkey PRIMARY KEY (pemeriksaan_id, staff_id);
ALTER TABLE ONLY public.pemeriksaan_terapis
    ADD CONSTRAINT pemeriksaan_terapis_pemeriksaan_id_fkey FOREIGN KEY (pemeriksaan_id) REFERENCES public.pemeriksaan(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.pemeriksaan_terapis
    ADD CONSTRAINT pemeriksaan_terapis_staff_id_fkey FOREIGN KEY (staff_id) REFERENCES public.staff(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.pemeriksaan
    ADD CONSTRAINT pemeriksaan_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX sessions_one_running_per_therapist ON public.sessions USING btree (therapist_id) WHERE (status = 'in_progress'::public.session_status);
CREATE INDEX sessions_patient_id_scheduled_start_idx ON public.sessions USING btree (patient_id, scheduled_start DESC);
CREATE INDEX sessions_therapist_id_scheduled_start_idx ON public.sessions USING btree (therapist_id, scheduled_start);
CREATE TRIGGER branches_touch BEFORE UPDATE ON public.branches FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER invoices_touch BEFORE UPDATE ON public.invoices FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER patients_touch BEFORE UPDATE ON public.patients FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER payments_touch BEFORE UPDATE ON public.payments FOR EACH ROW EXECUTE FUNCTION public.touch_updated_at();
CREATE TRIGGER services_touch BEFORE UPDATE ON public.services FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER sessions_touch BEFORE UPDATE ON public.sessions FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER staff_touch BEFORE UPDATE ON public.staff FOR EACH ROW EXECUTE FUNCTION public.touch_row();
CREATE TRIGGER packages_touch BEFORE UPDATE ON public.packages FOR EACH ROW EXECUTE FUNCTION public.touch_row();
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_approved_by_fkey FOREIGN KEY (approved_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_dp_invoice_fk FOREIGN KEY (dp_invoice_id) REFERENCES public.invoices(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_preferred_staff_id_fkey FOREIGN KEY (preferred_staff_id) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_responded_by_fkey FOREIGN KEY (responded_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_service_id_fkey FOREIGN KEY (service_id) REFERENCES public.services(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.bookings
    ADD CONSTRAINT bookings_session_fk FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.consents
    ADD CONSTRAINT consents_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_issued_by_fkey FOREIGN KEY (issued_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.invoices
    ADD CONSTRAINT invoices_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.patient_accounts
    ADD CONSTRAINT patient_accounts_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.patient_addresses
    ADD CONSTRAINT patient_addresses_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_archived_by_fkey FOREIGN KEY (archived_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_home_branch_id_fkey FOREIGN KEY (home_branch_id) REFERENCES public.branches(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.patients
    ADD CONSTRAINT patients_merged_into_id_fkey FOREIGN KEY (merged_into_id) REFERENCES public.patients(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_collected_by_fkey FOREIGN KEY (collected_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES public.invoices(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_package_ownership_fk FOREIGN KEY (package_ownership_id) REFERENCES public.package_ownerships(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_proof_attachment_fk FOREIGN KEY (proof_attachment_id) REFERENCES public.attachments(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.payments
    ADD CONSTRAINT payments_verified_by_fkey FOREIGN KEY (verified_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.pemeriksaan
    ADD CONSTRAINT pemeriksaan_booking_id_fkey FOREIGN KEY (booking_id) REFERENCES public.bookings(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.pemeriksaan
    ADD CONSTRAINT pemeriksaan_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.pemeriksaan
    ADD CONSTRAINT pemeriksaan_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.rooms
    ADD CONSTRAINT rooms_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.service_branches
    ADD CONSTRAINT service_branches_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.service_branches
    ADD CONSTRAINT service_branches_service_id_fkey FOREIGN KEY (service_id) REFERENCES public.services(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_booking_id_fkey FOREIGN KEY (booking_id) REFERENCES public.bookings(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_rescheduled_from_id_fkey FOREIGN KEY (rescheduled_from_id) REFERENCES public.sessions(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_room_id_fkey FOREIGN KEY (room_id) REFERENCES public.rooms(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_service_id_fkey FOREIGN KEY (service_id) REFERENCES public.services(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_therapist_id_fkey FOREIGN KEY (therapist_id) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.staff_roles
    ADD CONSTRAINT staff_roles_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.staff_roles
    ADD CONSTRAINT staff_roles_staff_id_fkey FOREIGN KEY (staff_id) REFERENCES public.staff(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.approvals
    ADD CONSTRAINT approvals_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.approvals
    ADD CONSTRAINT approvals_decided_by_fkey FOREIGN KEY (decided_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.approvals
    ADD CONSTRAINT approvals_requested_by_fkey FOREIGN KEY (requested_by) REFERENCES public.staff(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.availability_blocks
    ADD CONSTRAINT availability_blocks_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.availability_blocks
    ADD CONSTRAINT availability_blocks_staff_id_fkey FOREIGN KEY (staff_id) REFERENCES public.staff(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.home_visits
    ADD CONSTRAINT home_visits_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.invoice_items
    ADD CONSTRAINT invoice_items_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES public.invoices(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.invoice_items
    ADD CONSTRAINT invoice_items_package_id_fkey FOREIGN KEY (package_id) REFERENCES public.packages(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.invoice_items
    ADD CONSTRAINT invoice_items_service_id_fkey FOREIGN KEY (service_id) REFERENCES public.services(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.leave_requests
    ADD CONSTRAINT leave_approval_fk FOREIGN KEY (approval_id) REFERENCES public.approvals(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.leave_requests
    ADD CONSTRAINT leave_requests_staff_id_fkey FOREIGN KEY (staff_id) REFERENCES public.staff(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_branches
    ADD CONSTRAINT package_branches_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_branches
    ADD CONSTRAINT package_branches_package_id_fkey FOREIGN KEY (package_id) REFERENCES public.packages(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_ownerships
    ADD CONSTRAINT package_ownerships_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_ownerships
    ADD CONSTRAINT package_ownerships_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES public.invoices(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.package_ownerships
    ADD CONSTRAINT package_ownerships_package_id_fkey FOREIGN KEY (package_id) REFERENCES public.packages(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_ownerships
    ADD CONSTRAINT package_ownerships_patient_id_fkey FOREIGN KEY (patient_id) REFERENCES public.patients(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_services
    ADD CONSTRAINT package_services_package_id_fkey FOREIGN KEY (package_id) REFERENCES public.packages(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_services
    ADD CONSTRAINT package_services_service_id_fkey FOREIGN KEY (service_id) REFERENCES public.services(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_usages
    ADD CONSTRAINT package_usages_package_ownership_id_fkey FOREIGN KEY (package_ownership_id) REFERENCES public.package_ownerships(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.package_usages
    ADD CONSTRAINT package_usages_payment_id_fkey FOREIGN KEY (payment_id) REFERENCES public.payments(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.package_usages
    ADD CONSTRAINT package_usages_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE SET NULL;
ALTER TABLE ONLY public.receipt_counters
    ADD CONSTRAINT receipt_counters_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.receipts
    ADD CONSTRAINT receipts_branch_id_fkey FOREIGN KEY (branch_id) REFERENCES public.branches(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.receipts
    ADD CONSTRAINT receipts_invoice_id_fkey FOREIGN KEY (invoice_id) REFERENCES public.invoices(id) ON DELETE CASCADE;
ALTER TABLE ONLY public.templates
    ADD CONSTRAINT templates_service_id_fkey FOREIGN KEY (service_id) REFERENCES public.services(id) ON DELETE CASCADE;
-- Keamanan: aplikasi tidak memakai Data API Supabase (backend terhubung langsung sebagai postgres).
-- Tutup akses anon/authenticated & aktifkan RLS (tanpa policy = tertutup) di semua tabel.



CREATE TABLE public.laravel_forms (
    id bigserial PRIMARY KEY,
    "timestamp" text,
    patient_id uuid NOT NULL REFERENCES public.patients (id) ON DELETE CASCADE,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX laravel_forms_patient_id_idx ON public.laravel_forms USING btree (patient_id);
ALTER TABLE public.laravel_forms ENABLE ROW LEVEL SECURITY;
CREATE INDEX patients_number_idx ON public.patients USING btree (number);
