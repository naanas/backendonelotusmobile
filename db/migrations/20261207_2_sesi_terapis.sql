-- Penanda terapis menangani pasien (menu Sesi di aplikasi staf) + pemetaan nama terapis pemeriksaan lama.
--
-- 1. Satu terapis hanya satu sesi `in_progress` dalam satu waktu: sudah dijaga indeks lama
--    sessions_one_running_per_therapist (schema.sql), tidak dibuat ulang.
-- 2. pemeriksaan.session_id: pemeriksaan yang diisi dari sesi.
-- 3. pemeriksaan_terapis: terapis (akun staf) yang menangani tiap pemeriksaan — bisa lebih dari satu
--    (data Laravel sering "Aksin dan Faris").
-- 4. Pemetaan teks lama: therapist_name dirapikan jadi nama kanonik dipisah koma ("Aksin, Faris") dan
--    ditautkan ke akun staf bila ada. Teks asli disimpan di therapist_name_asli. Baris yang memuat kata
--    yang tidak dikenali (mis. "stretching dan Rehab", "hs") dibiarkan apa adanya.
-- Idempoten. Sudah diterapkan ke DB produksi 2026-12-07.

BEGIN;

CREATE INDEX IF NOT EXISTS sessions_therapist_id_scheduled_start_idx
  ON public.sessions (therapist_id, scheduled_start);

ALTER TABLE public.pemeriksaan ADD COLUMN IF NOT EXISTS session_id uuid REFERENCES public.sessions (id) ON DELETE SET NULL;
ALTER TABLE public.pemeriksaan ADD COLUMN IF NOT EXISTS therapist_name_asli text;

CREATE TABLE IF NOT EXISTS public.pemeriksaan_terapis (
  pemeriksaan_id bigint NOT NULL REFERENCES public.pemeriksaan (id) ON DELETE CASCADE,
  staff_id uuid NOT NULL REFERENCES public.staff (id) ON DELETE CASCADE,
  PRIMARY KEY (pemeriksaan_id, staff_id)
);
CREATE INDEX IF NOT EXISTS pemeriksaan_terapis_staff_id_idx ON public.pemeriksaan_terapis (staff_id);
CREATE INDEX IF NOT EXISTS pemeriksaan_session_id_idx ON public.pemeriksaan (session_id) WHERE session_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS pemeriksaan_booking_id_idx ON public.pemeriksaan (booking_id) WHERE booking_id IS NOT NULL;

-- ---- pemetaan nama lama ----

UPDATE public.pemeriksaan SET therapist_name_asli = therapist_name
WHERE therapist_name_asli IS NULL AND therapist_name IS NOT NULL;

-- kata → nama kanonik (+ username akun staf bila ada). Kata pengisi (dan, terapis, pak, …) diabaikan.
CREATE TEMP TABLE terapis_alias (kata text PRIMARY KEY, nama text, username text) ON COMMIT DROP;
INSERT INTO terapis_alias VALUES
  ('aksin','Aksin','terapisaksin'), ('askin','Aksin','terapisaksin'), ('aksisn','Aksin','terapisaksin'), ('aksi6','Aksin','terapisaksin'),
  ('armando','Armando','terapisarmando'), ('armando69','Armando','terapisarmando'), ('arm','Armando','terapisarmando'),
  ('arman','Armando','terapisarmando'), ('mando','Armando','terapisarmando'), ('armabdo','Armando','terapisarmando'),
  ('zeldy','Armando','terapisarmando'), ('zheldy','Armando','terapisarmando'),
  ('weni','Weni','terapisweni'), ('wemi','Weni','terapisweni'), ('wenu','Weni','terapisweni'), ('wenin','Weni','terapisweni'),
  ('wenj','Weni','terapisweni'), ('wenni','Weni','terapisweni'),
  ('faris','Faris','terapisfaris'), ('fariw','Faris','terapisfaris'),
  ('pandu','Pandu','terapispandu'),
  ('wildhan','Wildhan','terapiswildhan'), ('wildan','Wildhan','terapiswildhan'), ('wikdhan','Wildhan','terapiswildhan'),
  ('wildjan','Wildhan','terapiswildhan'),
  ('helen','Helen','terapishelen'), ('heen','Helen','terapishelen'), ('heleb','Helen','terapishelen'),
  ('ibnu','Ibnu','terapisibnu'), ('irvan','Irvan','terapisirvan'), ('naufal','Naufal','terapisnaufal'),
  ('putra','Putra','terapisputra'), ('agung','Agung','terapisagung'), ('usama','Usama','terapisusama'),
  ('usamah','Usama','terapisusama'), ('syafrie','Syafrie','terapissyafri'), ('syafri','Syafrie','terapissyafri'),
  -- belum punya akun staf: nama saja
  ('fandy','Fandy',NULL), ('fandi','Fandy',NULL),
  ('farida','Farida',NULL), ('faridah','Farida',NULL), ('faridaa','Farida',NULL), ('faridatus','Farida',NULL),
  ('frida','Farida',NULL), ('farid','Farida',NULL), ('faridq','Farida',NULL), ('fatida','Farida',NULL),
  ('dyah','Dyah',NULL), ('dya','Dyah',NULL), ('diyah','Dyah',NULL),
  ('mita','Mita',NULL), ('iche','Iche',NULL), ('aldi','Aldi',NULL), ('ferdian','Ferdian',NULL);

CREATE TEMP TABLE terapis_abaikan (kata text PRIMARY KEY) ON COMMIT DROP;
INSERT INTO terapis_abaikan VALUES ('dan'),('dna'),('terapis'),('pak'),('ustad'),('m'),('g'),('dwi'),('aprilia'),
  ('pamungkas'),('sungadah'),('batu');

CREATE TEMP TABLE terapis_kata ON COMMIT DROP AS
SELECT x.id, k.kata, k.urut
FROM public.pemeriksaan x
CROSS JOIN LATERAL regexp_split_to_table(lower(x.therapist_name_asli), '[^a-z0-9]+') WITH ORDINALITY AS k(kata, urut)
WHERE x.therapist_name_asli IS NOT NULL AND k.kata <> ''
  AND NOT EXISTS (SELECT 1 FROM terapis_abaikan a WHERE a.kata = k.kata);

-- hanya baris yang semua katanya dikenali
CREATE TEMP TABLE terapis_peta ON COMMIT DROP AS
SELECT t.id, a.nama, a.username, min(t.urut) AS urut
FROM terapis_kata t JOIN terapis_alias a ON a.kata = t.kata
WHERE NOT EXISTS (SELECT 1 FROM terapis_kata u WHERE u.id = t.id
                  AND NOT EXISTS (SELECT 1 FROM terapis_alias b WHERE b.kata = u.kata))
GROUP BY t.id, a.nama, a.username;

UPDATE public.pemeriksaan x SET therapist_name = m.nama
FROM (SELECT id, string_agg(nama, ', ' ORDER BY urut) AS nama FROM terapis_peta GROUP BY id) m
WHERE x.id = m.id AND x.therapist_name IS DISTINCT FROM m.nama;

INSERT INTO public.pemeriksaan_terapis (pemeriksaan_id, staff_id)
SELECT p.id, s.id FROM terapis_peta p JOIN public.staff s ON s.username = p.username
ON CONFLICT DO NOTHING;

COMMIT;
