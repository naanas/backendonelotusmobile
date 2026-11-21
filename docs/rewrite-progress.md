> **21 Nov 2026 — arah baru:** backend ditulis ulang mengikuti sistem Laravel lama (lihat `README.md`,
> `internal/klinik`, `db/schema.sql`). Catatan di bawah ini adalah riwayat backend lama (booking, kasir, owner,
> aplikasi pasien) yang sudah dihapus dari branch `laravel-flow`.

# Rewrite One Lotus API v1 (spec `docs/backend-spec.md`) — progres

Branch: `spec-v1` (repo backend & onelotusmobile). Aplikasi lama (`main`/`master`) tetap jalan sampai cutover.

## Keputusan
- Tabel spec di schema **public** (bukan `app`). Tabel Laravel (`users`, `data_pasiens`, `perawatan`, …) & `web_*` tetap.
- Backend memakai role pemilik (DB_USER sekarang), tanpa role `onelotus_api`.
- Laravel admin → owner + cashier, user → therapist; akun `user` dilewati.
- Data Laravel boleh melanggar validasi baru: `patients.birth_date` null & nama pendek hanya untuk `legacy_id` terisi.
- Website company profile (gin, `/api/v1/*`, tabel `web_*`) dipasang apa adanya di router chi.

## Migrasi DB (monorepo `supabase/migrations`)
| File | Isi | Status |
|---|---|---|
| 007_spec_schema.sql | 65 tabel spec, buang tabel aplikasi lama, bawa cabang/ruang/layanan | diuji lokal ✓ |
| 008_seed_reference.sql | area tubuh, app_config, bucket | diuji lokal ✓ |
| 009_legacy_to_spec.sql | users/data_pasiens/perawatan → staff/patients/legacy_records (idempoten) | diuji lokal ✓ |
| 010_auth_refresh_reuse.sql | auth_sessions.previous_refresh_hash (deteksi refresh token dipakai ulang) | diuji lokal ✓ |

Urutan cutover: 007 → 008 → `laravel_import.py` dump → 009 → 010.

**Supabase (19 Okt 2026):** 007, 008, 010 + akun demo (`supabase/seed_akun_demo_v1.sql`, password Sip123456) sudah
dijalankan lewat MCP. **Belum:** import dump Laravel + 009 → `zsh supabase/jalankan_cutover_v1.sh` (melewati 007/008).
Backend `main` di Render memakai tabel lama yang sudah dibuang 007 → perlu deploy `spec-v1`.

## Backend
Stack: chi + oapi-codegen (strict) + pgx + sqlc. `go generate`: lihat `internal/http/api/oapi.yaml`, `sqlc.yaml`.

| Fase | Modul | Status |
|---|---|---|
| fondasi | config, apperr, JWT EdDSA, argon2id+bcrypt, middleware (auth, versi, maintenance, ganti password), stub 501 | ✓ |
| 0 | app/config, auth staf (+deteksi refresh dicuri), me, devices, notif settings, notifikasi, staf, approvals (reset password, cuti), audit, search | ✓ 16/16 diuji manual |
| 1 | pasien (cek ganda trigram, If-Match, arsip, gabung, ringkasan, catatan lama), intake QR, sesi & slot (advisory lock), transisi §7.1 (+tagihan draft), pindah massal, rekam sesi (konflik → conflict_copy, addendum, revisi), lampiran (Supabase Storage), home visit (check-in GPS), bekal offline, cuti/blok, template, layanan, cabang | ✓ 58/58 diuji manual (unggah file belum diuji: butuh SUPABASE_SERVICE_ROLE_KEY) |
| 2 | tagihan (urutan potongan §6.4.4, voucher, diskon manual + approval, poin), pembayaran (tunai/paket/poin/transfer + verifikasi, Tripay QRIS/VA/e-wallet/link + callback HMAC + cek ulang), struk (nomor berurutan, PDF, kirim WA), refund (+approval, paket/poin/komisi balik), piutang & pengingat, kas terapis & tutup kas, komisi (estimasi saat sesi selesai, approve, dibayar), booking web/app, laporan OW-01/04 (10 laporan), ekspor PDF/xlsx, audit log, rekonsiliasi Tripay, kampanye, paket/voucher/aturan komisi/pengumuman/cabang/poin, webhook WA, SSE `/v1/events`, job terjadwal (outbox WA/push, kedaluwarsa, pengingat H-1, follow-up H+3, dll.) | ✓ 63/63 diuji manual (Tripay & unggah belum: butuh kunci) |
| 3 | login pasien OTP WA (batas kirim/salah), penautan data lama (tanggal lahir, maks 3×), daftar, beranda, profil, persetujuan, alamat, katalog, booking (ubah/batal sebelum batas), riwayat sesi tanpa analisa, latihan + log (kata nyeri → notifikasi terapis), tagihan & bayar online, beli paket, poin, hapus akun; pustaka & program latihan | ✓ 39/39 diuji manual |

## Flutter (onelotusmobile)
| Bagian | Status |
|---|---|
| Lapisan data ke kontrak v1 (branch `spec-v1`): JWT + refresh otomatis saat 401, `X-Device-Id`/`X-Branch-Id`, error envelope, paging kursor, Idempotency-Key & If-Match di outbox | ✓ |
| Adaptor `lib/data/api/v1.dart`: model UI lama tetap, status sesi + status tagihan → status tampilan, area tubuh `slug:sisi` ↔ `area_code/side/mode` | ✓ |
| Tes: 95 tes lolos; `test/contract/live_api_test.dart` lolos ke backend lokal (`--dart-define=LIVE_API=...`) | ✓ |
| Kasir fase 2: tagihan (KS-09), rincian + voucher/diskon/poin, bayar (tunai/QRIS/transfer+bukti/paket/poin/link), struk, refund, jual paket, riwayat transaksi, verifikasi transfer, terima kas terapis, tutup kas, piutang | ✓ |
| Terapis: check-in GPS home visit, tagih di lokasi, kas dibawa + serah ke kasir, komisi saya, kirim program latihan | ✓ |
| Owner: laporan (tab), ekspor, audit log, rekonsiliasi, rekap & aturan komisi, layanan (bisa ubah), paket, voucher, poin, template WA, pengingat massal, pengumuman, pustaka latihan; Persetujuan + refund/diskon manual/usulan latihan/selisih kas | ✓ |
| Pusat notifikasi staf (UM-09) dengan deep link `onelotus://…` → layar sesuai peran | ✓ |
| Aplikasi pasien (`lib/data/pasien/pasien_app_api.dart`): booking + slot, ubah/batal, bayar online (QRIS/VA/e-wallet, pantau sampai lunas), struk, paket & beli paket, poin & referral, latihan + detail + log, riwayat sesi, notifikasi + preferensi, alamat (titik GPS) | ✓ |
| Tidak ada lagi layar `OlUnavailable*`; `flutter analyze` bersih, 95 tes lolos | ✓ |
| Diuji lokal dengan token pasien: cabang, slot, booking → ubah → batal, tagihan/paket/poin/latihan/riwayat/alamat/consent/notifikasi. Belum diuji: Tripay & Storage (belum ada kunci) | — |

## Env baru (Render)
`JWT_PRIVATE_KEY` (base64 seed Ed25519), `SUPABASE_URL` (default proyek nycuvpbvozmihdnjstrl), `SUPABASE_SERVICE_ROLE_KEY`,
`TRIPAY_API_KEY` / `TRIPAY_PRIVATE_KEY` / `TRIPAY_MERCHANT_CODE` / `TRIPAY_PRODUCTION` (kosong = non-tunai nonaktif),
`TRIPAY_CUSTOMER_EMAIL`, `WA_PROVIDER` (`log` | `fonnte` + `FONNTE_TOKEN`; `WA_ALLOWLIST` = nomor uji saja, kosong = semua) & `PUSH_PROVIDER` (`log`),
`WA_WEBHOOK_SECRET`, `MOBILE_OTP_DEV_LOG` (hanya dev).

## TODO(workshop) yang tersentuh fase 2–3
Harga member (`app_config.member_pricing.enabled`, definisi member), dasar komisi (sementara harga snapshot), DP booking,
captcha website, penyedia WA & push, retensi data saat hapus akun, batas "paket hampir habis" (=1).

## TODO(workshop) yang tersentuh fase 1
- `patients.PackageLowRemaining` (=1), ongkos transport saat batal di lokasi, harga member di tagihan draft,
  `app_config.policy_url` & `intake_base_url` (belum diisi), komisi estimasi (fase 2), WA ke pasien (worker fase 2).

## Penyimpangan dari spec (sengaja, kecil)
- `GET /v1/staff`: kasir (sessions.read_all) mendapat terapis aktif cabangnya saja — spec tidak punya daftar terapis untuk KS-06/KS-08.
- `GET /v1/branches/{id}/intake-token` (route chi biasa): token QR yang berlaku — spec hanya punya rotate.
- Daftar blok jam & cuti terapis di aplikasi diambil dari `/v1/therapists/{id}/week` (tidak ada endpoint daftar).
- Riwayat rekam pasien = `/patients/{id}/sessions` + `/sessions/{id}/record` per sesi (tidak ada daftar rekam per pasien).
- `GET /v1/slots` & `GET /v1/branches` boleh dipanggil token pasien (booking PS-08): slot wajib `branch_id`, cabang = semua cabang aktif tanpa ruang.
- `GET /v1/payments/{id}/proof` (route chi biasa, `payments.verify_transfer`): URL bertanda tangan bukti transfer untuk KS-15.

## Catatan teknis
- Handler: `internal/http/h_*.go` (method pada `Server`), service per modul `internal/<modul>/service.go`.
  Endpoint baru: implementasikan method di `Server`; yang belum ada otomatis 501 (`api.StrictUnimplemented`).
- Generate: `oapi-codegen -config internal/http/api/oapi.yaml docs/openapi.yaml && go run ./tools/genstub`;
  `sqlc generate` (skema `db/schema.sql` = bagian tabel dari 007 + 010).
- Ringkas kontrak endpoint: `tools/opsummary.py <prefix>` (butuh pyyaml).
- Website lama (gin) dipasang di `/api`; paket JWT admin website dipindah ke `internal/webauth`.
- `time.Local = UTC` di main; konversi WIB eksplisit (`sessions.Jakarta`). Filter status sesi dikirim sebagai `text[]`
  (pgx tidak bisa encode array enum). Kolom `inet` jangan di-`SELECT *` (pgx gagal scan ke *string).
- Kemiripan nama (cek ganda) dihitung di Go (`patients.Similarity`, setara pg_trgm) agar tidak bergantung search_path.
- Idempotency-Key: `internal/http/idempotency.go` (`idempotent(...)`), If-Match: `ifMatch(...)`.

## Perubahan 21 Okt 2026 (permintaan user)
- **Login pasien pakai password.** Daftar = OTP WhatsApp (`purpose=register`) + buat password → `POST /v1/auth/patient/register`.
  Masuk = `POST /v1/auth/patient/login` (nomor HP + password, kunci 5 menit setelah 5× salah).
  Lupa password = OTP (`purpose=reset_password`) + `POST /v1/auth/patient/password/reset` (sesi lain dicabut).
  `POST /v1/auth/patient/verify` (login OTP) dihapus. Akun lama tanpa password → diarahkan ke Lupa password.
- **QR intake dihapus total** (WB-01/KS-02): endpoint `/v1/public/intake*`, `/v1/intake*`, `/v1/branches/{id}/intake-token*`,
  paket `internal/intake`, tabel `intake_submissions`, kolom `branches.intake_token`. Keluhan & data diri kini diisi di
  form booking aplikasi pasien (dikirim sebagai catatan booking + PATCH profil untuk isian yang kosong).
- **Tabel dihapus** (migrasi 012): tulis-saja `session_status_events`, `service_price_history`, `campaigns`,
  `account_deletion_requests` (jejak kini di `audit_logs`), dan bawaan Laravel `forms`, `permissions`,
  `model_has_permissions`, `role_has_permissions`, `password_resets`, `failed_jobs`, `migrations`.
- Migrasi: `011_patient_password.sql` (tambahan, aman untuk backend lama; sudah diterapkan di Supabase) →
  deploy backend baru → `012_cleanup_tables.sql` (penghapusan).

## 23 Okt 2026 — Lampiran terenkripsi
- Unggah lampiran gagal `storage_unavailable` karena `SUPABASE_SERVICE_ROLE_KEY` kosong (wajib di `.env` & Render).
- Lampiran (rontgen, foto, bukti transfer) tidak lagi memakai signed URL Supabase. Aplikasi `PUT /v1/uploads/{id}/content`
  → server mengenkripsi AES-256-GCM (`internal/platform/filecrypt`, kunci `FILE_ENCRYPTION_KEY` base64 32 byte, AAD = id lampiran)
  → ciphertext `*.enc` di bucket privat. Lihat: `GET /v1/attachments/{id}/content` (login staf + hak akses, rontgen butuh
  `attachments.xray.read`, diaudit, `Cache-Control: no-store`). `/v1/attachments/{id}/url` & `/v1/payments/{id}/proof`
  mengembalikan alamat API itu. Isi dicek sesuai mime (HTML/skrip menyamar ditolak).
- Kunci hilang/berganti = file lama tak bisa dibuka. Simpan kunci di password manager; nilai sama di lokal & Render.
- Flutter: `ApiClient.getBytes/putBytes`, `LampiranSection` (foto & rontgen) di rekam sesi TR-04, bukti transfer via `Image.memory`.
- Hapus akun pasien kini melepas `patient_id` & password; daftar ulang nomor yang pernah dihapus mulai dari nol (wajib
  hubungkan data + tanggal lahir lagi). Sebelumnya akun lama hidup lagi lengkap dengan sambungan data pasien → persetujuan
  & hubungkan data terlewat, dan nomor yang pindah tangan bisa langsung melihat data medis pemilik lama.
- Aplikasi: sesudah buat password selalu ke halaman Persetujuan (draf persetujuan lama di HP dibuang).

## 20 Nov 2026 — Alur Laravel (admin & terapis), branch `laravel-flow`
- Aplikasi staf mengikuti sistem Laravel lama: peran **admin** (`admin`/`owner`) & **terapis** (`therapist`). Kasir tidak
  punya menu lagi di aplikasi. Fitur pasien tidak berubah.
- Izin terapis ditambah `patients.read/write/archive` + `exports.create` (Laravel: user melihat & mengelola semua pasien).
  Tanpa `patients.contact.read` → nomor HP disamarkan; alamat kini tetap tampil. PATCH pasien dengan `phone` kosong =
  nomor lama dipertahankan (terapis tidak melihat nomornya).
- Rute chi di luar spec (`internal/http/h_klinik.go`):
  `GET|POST /v1/patients/{id}/examinations`, `PATCH|DELETE /v1/examinations/{id}` (pemeriksaan = `sys.legacy_records`),
  `GET /v1/examinations/monthly?month=YYYY-MM` (pemeriksaan + rekam sesi), `GET /v1/examinations/monthly.xlsx`,
  `POST /v1/public/registrations` (form Next.js `../formulir-pasien`, 5 kiriman/IP/10 menit + honeypot),
  `GET /v1/registrations`, `POST /v1/registrations/{id}/accept|reject`.
- Migrasi **`db/migrations/013_laravel_flow.sql`** (idempoten): id otomatis + `created_by`/`updated_at` di
  `legacy_records`, tabel `sys.registration_forms`. Wajib dijalankan di Supabase sebelum deploy branch ini.
- Diuji lokal (Postgres 16 portabel + backend + Next.js): 33 cek E2E lolos.
