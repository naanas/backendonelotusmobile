-- =====================================================================
-- Proposal mitra v2 (16 Okt 2026): nilai config baru.
-- Detail aturan: docs/spec-update-2026-10-16.md (CHG-01 … CHG-09)
-- =====================================================================
set search_path = app, public;

insert into app.app_config (key, value) values
  -- CHG-01 · tagihan langsung terbit saat sesi selesai, supaya pasien bisa bayar dari aplikasi
  ('auto_issue_invoice', 'true'::jsonb),
  -- CHG-02 · Tripay: channel aktif (kode channel Tripay), masa berlaku, penanggung biaya (workshop)
  ('tripay', '{"channels":["QRIS","BRIVA","BNIVA","MANDIRIVA","BCAVA","OVO","DANA","SHOPEEPAY"],
              "va_expiry_min":1440, "ewallet_expiry_min":60, "fee_bearer":"merchant",
              "ip_allowlist":[]}'::jsonb),
  -- CHG-05 · lisensi & paket. model: purchase | subscription. plan: dasar | bisnis | lengkap
  --          Hanya diubah VELTECH (SQL / endpoint ops), tidak lewat /v1/settings.
  ('license', '{"model":"purchase","plan":"dasar","max_staff":5,"extra_branches":0,
               "valid_until":null,"grace_days":14}'::jsonb),
  -- CHG-07 · transisi: impor delta dari sistem existing selama uji coba
  ('legacy_sync', '{"enabled":false,"last_run_at":null}'::jsonb)
on conflict (key) do nothing;

-- CHG-01: jenis notifikasi baru (kolom notifications.type berupa text, tidak perlu ubah enum)
comment on table app.notifications is
  'Jenis: session.*, booking.new, intake.new, invoice.issued, session.ready_to_bill, payment.paid|failed|amount_mismatch, '
  'cash.*, approval.*, commission.approved, leave.decided, reconciliation.mismatch, license.expiring, exercise.note_from_patient, announcement';

-- CHG-02: jejak callback mentah untuk audit & debugging (tanpa data kartu/rekening; Tripay tidak mengirimnya)
create table if not exists app.payment_callbacks (
  id            bigint generated always as identity primary key,
  gateway       app.payment_gateway not null,
  gateway_ref   text,
  merchant_ref  text,
  event         text,
  signature_ok  boolean not null,
  status        text,
  amount        bigint,
  outcome       text not null check (outcome in ('applied','duplicate','rejected_signature','amount_mismatch','unknown_ref','error')),
  remote_ip     inet,
  received_at   timestamptz not null default now(),
  payload       jsonb not null
);
create index if not exists payment_callbacks_ref_idx on app.payment_callbacks (gateway, gateway_ref);
alter table app.payment_callbacks enable row level security;
grant select, insert on app.payment_callbacks to onelotus_api;   -- append-only dari sisi API

-- =====================================================================
-- CHG-10: fitur yang sudah ada di FE Flutter tapi belum di skema
-- =====================================================================
-- Harga layanan per cabang (null = pakai harga pusat di services)
alter table app.service_branches add column if not exists price        bigint check (price >= 0);
alter table app.service_branches add column if not exists member_price bigint check (member_price >= 0);

-- Item tambahan (Infrared, Kinesio tape) = layanan ber-kind addon, tanpa durasi slot sendiri
alter table app.services add column if not exists kind text not null default 'service' check (kind in ('service','addon'));
alter type app.item_kind add value if not exists 'addon';

-- Membership tahunan: paket tanpa kuota sesi, memberi diskon % selama masa berlaku
alter table app.packages add column if not exists kind text not null default 'session' check (kind in ('session','membership'));
alter table app.packages add column if not exists discount_percent int check (discount_percent between 1 and 100);
alter table app.packages drop constraint if exists packages_session_count_check;
alter table app.packages add constraint packages_kind_shape_check check (
  (kind = 'session'    and session_count >= 1 and discount_percent is null) or
  (kind = 'membership' and session_count = 0  and discount_percent is not null));

-- Komisi khusus sesi yang dibayar dengan paket
alter type app.commission_scope add value if not exists 'package_session';

-- CHG-09: token link bayar WB-02 (bukan id tagihan)
alter table app.invoices add column if not exists public_token text unique;
