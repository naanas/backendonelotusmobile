-- ============================================================================
-- Hapus tabel sistem lama (booking, kasir, owner, aplikasi pasien, schema sys) dari Supabase.
-- Jalankan SEKALI setelah db/schema.sql terpasang. Tabel Laravel (users, roles, model_has_roles,
-- data_pasiens, perawatan, forms, personal_access_tokens, form_pendaftaran) TIDAK disentuh.
-- ============================================================================
DROP SCHEMA IF EXISTS sys CASCADE;
DROP TABLE IF EXISTS
  public.app_config, public.auth_sessions, public.body_areas, public.bookings, public.branches, public.consents,
  public.invoices, public.otp_codes, public.patient_accounts, public.patient_addresses, public.patients,
  public.payments, public.rooms, public.service_branches, public.services, public.session_body_areas,
  public.session_records, public.sessions, public.staff, public.staff_roles
  CASCADE;
DO $$
DECLARE r record;
BEGIN
  -- Fungsi lama (audit_logs_immutable, normalize_phone, touch_row, touch_updated_at); skema baru tidak punya fungsi.
  FOR r IN SELECT p.oid::regprocedure AS sig FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
           WHERE n.nspname = 'public'
             AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e') LOOP
    EXECUTE format('DROP FUNCTION IF EXISTS %s CASCADE', r.sig);
  END LOOP;
  -- Tipe enum lama (staff_role, booking_status, dll.); skema baru tidak memakai enum.
  FOR r IN SELECT t.typname FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
           WHERE n.nspname = 'public' AND t.typtype = 'e'
             AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = t.oid AND d.deptype = 'e') LOOP
    EXECUTE format('DROP TYPE IF EXISTS public.%I CASCADE', r.typname);
  END LOOP;
END $$;
