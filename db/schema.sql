-- ============================================================================
-- One Lotus — skema database (mengikuti sistem Laravel lama, 21 Nov 2026)
--
-- Tabel Laravel  : users, roles, model_has_roles, data_pasiens, perawatan, forms
-- Tambahan       : personal_access_tokens (token login aplikasi mobile, gaya Laravel Sanctum)
--                  form_pendaftaran (kiriman form Next.js, pengganti Google Sheet "form1")
--
-- Waktu disimpan sebagai `timestamp` tanpa zona (UTC) persis seperti Laravel (config app.timezone = UTC).
-- Peran: 'admin' & 'user' (user = terapis). Admin saja yang melihat nomor HP & mengelola user.
-- ============================================================================

CREATE TABLE users (
  id             bigserial PRIMARY KEY,
  name           varchar(255) NOT NULL,
  username       varchar(255) NOT NULL UNIQUE,
  password       varchar(255) NOT NULL,          -- bcrypt (kompatibel dengan Hash::make Laravel)
  remember_token varchar(100),
  created_at     timestamp,
  updated_at     timestamp
);

CREATE TABLE roles (
  id         bigserial PRIMARY KEY,
  name       varchar(255) NOT NULL,
  guard_name varchar(255) NOT NULL DEFAULT 'web',
  created_at timestamp,
  updated_at timestamp,
  UNIQUE (name, guard_name)
);

CREATE TABLE model_has_roles (
  role_id    bigint NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
  model_type varchar(255) NOT NULL DEFAULT 'App\Models\User',
  model_id   bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY (role_id, model_id, model_type)
);
CREATE INDEX model_has_roles_model_idx ON model_has_roles (model_id, model_type);

CREATE TABLE data_pasiens (
  id           bigserial PRIMARY KEY,
  nama         varchar(255) NOT NULL,
  ttl          date NOT NULL,                    -- tanggal lahir
  tlp          varchar(255) NOT NULL,            -- nomor telepon
  alamat       varchar(255) NOT NULL,
  agama        varchar(255),
  gender       varchar(255) NOT NULL,            -- 'L' / 'P'
  instansi     varchar(255) NOT NULL,
  created_at   timestamp,
  updated_at   timestamp,
  nomor        bigint NOT NULL,                  -- nomor pasien
  hobi         varchar(255),
  tb           integer,                          -- tinggi badan (cm)
  bb           integer,                          -- berat badan (kg)
  tempat_lahir varchar(255)
);
CREATE INDEX data_pasiens_nomor_idx ON data_pasiens (nomor);
CREATE INDEX data_pasiens_nama_idx ON data_pasiens (lower(nama));

CREATE TABLE perawatan (
  id              bigserial PRIMARY KEY,
  data_pasien_id  bigint NOT NULL REFERENCES data_pasiens(id) ON DELETE CASCADE,
  keluhan         varchar(255),
  analisa         varchar(255),                  -- analisa & diagnosa
  treatment       varchar(255),
  bagian_penenang varchar(255),                  -- bagian yang diberikan penanganan
  kesimpulan      varchar(255),                  -- kesimpulan & rekomendasi
  terapis         varchar(255),
  created_at      timestamp,                     -- tanggal pemeriksaan
  updated_at      timestamp,
  penyebab        varchar(255),
  lama_cedera     varchar(255),
  hasil_rontgen   varchar(255)                   -- link MRI / rontgen
);
CREATE INDEX perawatan_pasien_idx ON perawatan (data_pasien_id, created_at);
CREATE INDEX perawatan_created_idx ON perawatan (created_at);

-- Penanda kiriman formulir yang sudah dijadikan pasien (sama dengan Laravel: dicocokkan lewat timestamp + nama).
CREATE TABLE forms (
  id             bigserial PRIMARY KEY,
  timestamp      varchar(255),
  data_pasien_id bigint REFERENCES data_pasiens(id) ON DELETE CASCADE,
  created_at     timestamp,
  updated_at     timestamp
);
CREATE INDEX forms_timestamp_idx ON forms (timestamp);

-- Token login aplikasi mobile (gaya Laravel Sanctum). Token mentah hanya dikirim sekali ke aplikasi;
-- yang disimpan hanya SHA-256-nya.
CREATE TABLE personal_access_tokens (
  id             bigserial PRIMARY KEY,
  tokenable_type varchar(255) NOT NULL DEFAULT 'App\Models\User',
  tokenable_id   bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name           varchar(255) NOT NULL,
  token          varchar(64) NOT NULL UNIQUE,
  abilities      text,
  last_used_at   timestamp,
  expires_at     timestamp,
  created_at     timestamp,
  updated_at     timestamp
);
CREATE INDEX personal_access_tokens_tokenable_idx ON personal_access_tokens (tokenable_type, tokenable_id);

-- Kiriman form pendaftaran pasien (pengganti Google Form/Sheet). Kolom mengikuti pertanyaan Google Form lama.
CREATE TABLE form_pendaftaran (
  id              bigserial PRIMARY KEY,
  timestamp       varchar(255) NOT NULL,         -- 'DD/MM/YYYY HH:MM:SS' WIB, seperti kolom Timestamp Google Sheet
  nama            varchar(255) NOT NULL,
  alamat          varchar(255) NOT NULL,
  tempat_lahir    varchar(255),
  tanggal_lahir   date NOT NULL,
  nomor_telepon   varchar(255) NOT NULL,
  jenis_kelamin   varchar(255) NOT NULL,         -- 'L' / 'P'
  instansi        varchar(255),
  berat_badan     integer,
  tinggi_badan    integer,
  hobi            varchar(255),
  keluhan         varchar(500),
  penyebab_cedera varchar(255),
  lama_cedera     varchar(255),
  rontgen         varchar(500),
  persetujuan     boolean NOT NULL DEFAULT false,
  ip              varchar(64),
  created_at      timestamp NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')
);
CREATE INDEX form_pendaftaran_ip_idx ON form_pendaftaran (ip, created_at);

INSERT INTO roles (id, name, guard_name, created_at, updated_at) VALUES
  (1, 'user', 'web', now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC'),
  (2, 'admin', 'web', now() AT TIME ZONE 'UTC', now() AT TIME ZONE 'UTC');
SELECT setval('roles_id_seq', 2);

-- Supabase membuka schema public lewat REST API (PostgREST). RLS tanpa policy = tertutup untuk anon/authenticated;
-- backend memakai user pemilik tabel (postgres) sehingga tetap bisa membaca/menulis.
ALTER TABLE users                  ENABLE ROW LEVEL SECURITY;
ALTER TABLE roles                  ENABLE ROW LEVEL SECURITY;
ALTER TABLE model_has_roles        ENABLE ROW LEVEL SECURITY;
ALTER TABLE data_pasiens           ENABLE ROW LEVEL SECURITY;
ALTER TABLE perawatan              ENABLE ROW LEVEL SECURITY;
ALTER TABLE forms                  ENABLE ROW LEVEL SECURITY;
ALTER TABLE personal_access_tokens ENABLE ROW LEVEL SECURITY;
ALTER TABLE form_pendaftaran       ENABLE ROW LEVEL SECURITY;
