# One Lotus — Spesifikasi Backend & Kontrak Data (Go + Supabase)

Versi 1.1 · 16 Oktober 2026 · Pasangan dokumen: `onelotus-mobile-ui-enhancement.md` (spec UI, 90 layar).

> **Perubahan v1.1** (Proposal Mitra v2): lihat `docs/spec-update-2026-10-16.md` (CHG-01…CHG-10). Bila bertabrakan dengan dokumen ini, dokumen itu yang berlaku.

| Berkas | Isi |
|---|---|
| `docs/backend-spec.md` | Dokumen ini: arsitektur, konvensi, aturan bisnis, state machine, sinkron offline, pembayaran |
| `docs/spec-update-2026-10-16.md` | Delta v1.1: bayar dari aplikasi pasien, keamanan Tripay, kontrol keamanan, lisensi & paket, ekspor data, transisi, data asli, akun keluarga |
| `docs/openapi.yaml` | Kontrak FE ↔ BE (OpenAPI 3.0, 176 endpoint, 119 skema) — sumber untuk generate kode Go & Dart |
| `docs/api-endpoints.md` | Katalog endpoint per modul + peran + layar + fase (dibuat otomatis) |
| `supabase/migrations/*.sql` | Skema database (65 tabel di schema `app`) + data awal |
| `supabase/scripts/legacy_import.sql` | Impor data dari sistem existing (Laravel/MySQL), diuji dengan dump asli |
| `tools/load_mysql_dump.py` | Dump phpMyAdmin → schema `legacy` di Postgres |
| `tools/gen_api.py` | Generator `openapi.yaml` + katalog — ubah di sini, jangan edit YAML manual |

Semua migration sudah diuji di PostgreSQL 16, dan `openapi.yaml` lolos validasi skema resmi OpenAPI 3.0.

---

## 1. Arsitektur

```
 Aplikasi Staf (Flutter) ─┐
 Aplikasi Pasien (Flutter)┼──HTTPS/JSON──▶  One Lotus API (Go)  ──pgx──▶  Supabase Postgres (schema app)
 Web intake WB-01 / web   ┘                  │   │    │                    Supabase Storage (bucket privat)
                                             │   │    └── River (job queue di Postgres): outbox WA/push, kedaluwarsa, pengingat, ekspor
                                             │   └── Payment gateway Tripay ◀── callback
                                             └── WhatsApp gateway · Firebase Cloud Messaging
```

**Keputusan inti**
1. **Aplikasi tidak bicara langsung ke Supabase.** Semua lewat API Go. Supabase dipakai sebagai Postgres terkelola + Storage. Alasannya: aturan bisnis (pembayaran, hak akses §7, audit log, penyamaran data) cukup ditulis sekali di Go, tidak tersebar di RLS policy dan klien.
2. **Auth dikelola API Go**, bukan Supabase Auth. Staf memakai username (bukan email) dan hash lama Laravel harus tetap bisa dipakai. Pasien memakai OTP WhatsApp, bukan SMS.
3. **Schema `app` tidak diekspos PostgREST.** RLS aktif tanpa policy (deny-all) sebagai pengaman kedua. API terhubung dengan role `onelotus_api`.
4. **Satu API untuk semua klien.** Prefix `/v1/patient/*` khusus token pasien, `/v1/public/*` tanpa login (intake, booking website), sisanya token staf.

## 2. Stack Go

| Kebutuhan | Pilihan | Catatan |
|---|---|---|
| Bahasa | Go 1.23+ | |
| Router | `go-chi/chi/v5` | Ringan, kompatibel `net/http` |
| Kode dari kontrak | `oapi-codegen` (strict server, chi) | Generate tipe & interface dari `docs/openapi.yaml` |
| Database | `jackc/pgx/v5` + `sqlc` | sqlc membaca `supabase/migrations` sebagai skema |
| Job queue | `riverqueue/river` | Antrean di Postgres yang sama: tanpa Redis |
| Validasi | `go-playground/validator/v10` + aturan domain | Pesan error Bahasa Indonesia (§12.3) |
| Password | argon2id (`alexedwards/argon2id`) + verifikasi bcrypt lama | Rehash ke argon2id saat login sukses |
| JWT | `golang-jwt/jwt/v5`, EdDSA (Ed25519) | Kunci di secret manager |
| Log | `log/slog` JSON | `request_id` + `ref` (OL-XXXX) di setiap error |
| Storage | Supabase Storage REST (signed URL) | Bucket privat |
| Push | Firebase Admin SDK Go | |
| Uji kontrak | `schemathesis` terhadap `openapi.yaml` di CI | |

**Struktur project**
```
onelotus-api/
  cmd/api/main.go            # HTTP server
  cmd/worker/main.go         # River worker (boleh satu binary dengan flag)
  internal/
    http/                    # handler hasil oapi-codegen + middleware (auth, branch, idempotency, audit, ratelimit)
    auth/  patients/  scheduling/  records/  billing/  payments/  cash/  commissions/
    reports/  notifications/  storage/  approvals/  catalog/  patientapp/
    db/                      # sqlc: queries/*.sql → gen/
    platform/                # config, logger, clock, idgen, errors (kode §6)
  docs/  supabase/  tools/
```
Setiap modul punya `service.go` (aturan bisnis, transaksi DB) dan `handler.go` (map HTTP ↔ service). Handler tidak boleh menulis SQL.

## 3. Konvensi API

| Aspek | Aturan |
|---|---|
| Base URL | `https://api.<domain>/v1` |
| Format | JSON, `snake_case`, UTF-8 |
| Respons sukses | `{"data": …}`; daftar: `{"data": [...], "page": {"next_cursor": "...", "has_more": true}}` |
| Respons error | `{"error": {"code", "message", "fields", "details", "ref"}}` (§6) |
| Paging | Kursor (`?cursor=&limit=20`, maks 100). Urutan default terbaru dulu |
| Waktu | ISO-8601 UTC (`2026-10-06T03:30:00Z`); klien tampilkan WIB. Tanggal murni `YYYY-MM-DD` |
| Uang | Bilangan bulat rupiah (`450000`), tidak pernah float |
| Nomor HP | Disimpan & dikirim E.164 `+6281234564417`; input `08…` dinormalisasi server |
| ID | UUID. Klien **boleh** mengirim `id` sendiri (UUID v7) untuk tulis offline |
| Header wajib | `Authorization: Bearer <access>`, `X-App-Version`, `X-Device-Id` |
| Header opsional | `X-Branch-Id` (cabang aktif), `Idempotency-Key`, `If-Match: <version>`, `X-Request-Id` |
| Versi app | `X-App-Version` < minimum → `426 app_outdated` (UM-02) |
| Pemeliharaan | Semua endpoint kecuali `/v1/app/config` → `503 maintenance` (UM-03) |
| Bahasa | Pesan error & notifikasi Bahasa Indonesia; staf "kamu", pasien "Anda" (tentukan dari tipe token) |

**Peran aktif.** Izin staf dihitung dari gabungan peran yang dimilikinya di cabang `X-Branch-Id`. Pilihan peran di UM-08 hanya mengatur menu di aplikasi, server tetap memeriksa izin per endpoint. `GET /v1/me` mengembalikan `permissions` efektif agar FE bisa menyembunyikan menu (§7: disembunyikan, bukan dinonaktifkan).

## 4. Autentikasi

| Alur | Detail |
|---|---|
| Login staf | `POST /v1/auth/staff/login` → access JWT 15 menit + refresh token opaque 30 hari (hash disimpan di `auth_sessions`). Gagal 5× → `locked_until = now()+5m` (`423 account_locked`). Pesan tidak membedakan username/password salah |
| Password lama Laravel | `password_hash` diawali `$2y$` → verifikasi bcrypt, lalu simpan ulang argon2id |
| Login pertama | `must_change_password=true` → semua endpoint selain `/auth/staff/first-login`, `/me`, `/app/config` → `403 password_change_required` |
| Refresh | Rotasi tiap pakai. Refresh token lama dipakai ulang → semua sesi subjek dicabut (deteksi pencurian) |
| PIN / biometrik (UM-07) | **Lokal di perangkat**, tidak dikirim ke server. Salah 5× → app menghapus token lokal |
| Ganti password | Mencabut semua `auth_sessions` lain milik staf |
| Pasien | `POST /v1/auth/patient/otp` (WA, kode 6 digit, 5 menit, kirim ulang ≥60 dtk, maks 5×/jam, salah 5× → tunggu 15 menit) → `verify` → token pasien. Penautan data lama: `link_status` + `POST /v1/patient/link` (tanggal lahir, maks 3×) |
| Klaim JWT | `sub`, `typ` (`staff`/`patient`), `sid` (id auth_session), `iat`, `exp`. Peran **tidak** di token (dibaca dari DB per request, di-cache 60 dtk) agar penonaktifan berlaku cepat |

## 5. Otorisasi (dari matriks §7 spec UI)

| Izin | Owner | Admin* | Terapis | Kasir |
|---|---|---|---|---|
| `sessions.read_all` | ✓ | ✓ | — (milik sendiri) | ✓ |
| `sessions.write` (buat/pindah/assign) | ✓ | ✓ | — (ajukan pindah) | ✓ |
| `sessions.transition.arrive` | ✓ | ✓ | — | ✓ |
| `sessions.transition.start/complete` | — | — | ✓ sesi sendiri | — |
| `patients.read` | ✓ | ✓ | ◐ pasien yang pernah/akan ditangani | ✓ |
| `patients.contact.read` (HP & alamat penuh) | ✓ | ✓ | ◐ saat home visit aktif | ✓ |
| `patients.write` / `archive` | ✓ | ✓ | — | ✓ |
| `patients.merge`, `restore` | ✓ | ✓ | — | — |
| `records.write` | — | — | ✓ | — |
| `records.read_full` (termasuk analisa) | ✓ | ✓ | ✓ | — (ringkasan saja) |
| `attachments.xray.read` | ✓ | ✓ | ✓ | — |
| `billing.read/write`, `payments.create` | ✓ | ✓ | ◐ hanya tagihan home visit sendiri | ✓ |
| `discount.manual` | ✓ | ✓ | — | ◐ di atas batas → approval |
| `payments.verify_transfer` | ✓ | ✓ | — | ✓ (bukan pengunggah) |
| `refunds.create` | ✓ | ✓ | — | ◐ di atas batas → approval |
| `cash.close` | 👁 | ✓ | — | ✓ |
| `commissions.read_own` / `manage` | ✓ manage | — | ✓ own | — |
| `reports.*`, `exports.*`, `settings.*`, `staff.*`, `audit.read` | ✓ | ◐ tanpa laporan keuangan & harga (workshop) | — | — |

\* Peran Admin klinik menunggu keputusan workshop (spec §16, Lampiran A.1).

**Penyamaran data (§10).** Bila peminta tidak punya `patients.contact.read`, serializer mengganti `phone` → `null` dan mengisi `phone_masked` (`••••4417`), serta `address` → `null`. Field `analysis` **tidak pernah** dikirim ke token pasien atau peran tanpa `records.read_full`. Penyamaran dilakukan di serializer, bukan di query, agar konsisten di semua endpoint.

## 6. Error

| HTTP | `code` | Kapan |
|---|---|---|
| 422 | `validation` | Isian salah; `fields` berisi pesan per field |
| 401 | `auth_expired` / `auth_invalid` | Token kedaluwarsa (klien refresh) / login salah |
| 403 | `forbidden`, `account_inactive`, `password_change_required` | |
| 404 | `not_found` | Termasuk data milik orang lain yang tidak boleh diketahui keberadaannya |
| 409 | `conflict`, `duplicate_patient`, `edit_conflict`, `invalid_transition`, `slot_unavailable`, `payment_double_guard`, `cash_closed`, `idempotency_mismatch`, `transfer_pending_verify` | |
| 410 | `qris_expired` | |
| 402 | `payment_failed` | |
| 423 | `account_locked` | `details.retry_after_sec` |
| 426 | `app_outdated` | |
| 429 | `rate_limited` | `Retry-After` header |
| 502 | `wa_send_failed` | Gateway WA gagal (data tetap tersimpan) |
| 503 | `maintenance` | |
| 500 | `server_error` | Selalu dengan `ref` |

Contoh:
```json
{"error":{"code":"duplicate_patient","message":"Pasien dengan nama & tanggal lahir ini sudah ada.",
  "details":{"candidates":[{"id":"…","number":387,"name":"Rina Setiawati","match_on":["name_birth_date"]}]},"ref":"OL-7F3A"}}
```
`edit_conflict` mengembalikan juga `"server": <SessionRecord terbaru>` agar ST-09 bisa menampilkan dua versi. Kode di atas sama persis dengan katalog §12.4 spec UI, sehingga FE cukup memetakan `code` → tampilan.

## 7. State machine

### 7.1 Sesi (`sessions.status`)

| Dari → Ke | Aksi API | Siapa | Efek samping |
|---|---|---|---|
| — → `pending_confirmation` | booking pasien/website | sistem | notifikasi `booking.new` ke kasir |
| `pending_confirmation` → `scheduled` | `bookings/{id}/accept` | kasir/owner | slot dikunci, WA ke pasien |
| — → `scheduled` | `POST /sessions` | kasir/owner | notifikasi terapis + pasien |
| — → `arrived` | `POST /sessions` `walk_in=true` | kasir/owner | |
| `scheduled` → `arrived` | `transitions {arrive}` | kasir/owner | ditolak bila data pasien belum lengkap; push `session.patient_arrived` ke terapis |
| `arrived` → `in_progress` | `transitions {start}` | terapis sesi itu | `started_at`; unique index: 1 sesi berjalan per terapis |
| `scheduled` (home visit, sudah check-in) → `in_progress` | `transitions {start}` | terapis | |
| `in_progress` → `completed` | `transitions {complete}` | terapis | butuh rekam sesi lengkap (keluhan, area, nyeri sebelum & sesudah, ≥1 treatment); **tagihan Draft dibuat** dari harga snapshot + item tambahan; komisi estimasi |
| `scheduled/arrived` → `no_show` | `transitions {no_show}` | kasir/terapis | alasan wajib |
| `pending/scheduled/arrived` → `cancelled` | `transitions {cancel}` | kasir/owner (pasien via booking) | alasan wajib, WA ke pasien |

Setiap perpindahan ditulis ke `session_status_events` + `audit_logs`. Perpindahan lain → `409 invalid_transition`. Jadwal dipindah = sesi lama `cancelled` (alasan "dipindah") + sesi baru dengan `rescheduled_from_id`, atau update jam langsung bila belum `arrived` (jejak di events).

### 7.2 Tagihan (`invoices.status`) & pembayaran

```
draft ──issue──▶ unpaid ──payment pending (QRIS/VA/link)──▶ awaiting_payment ──webhook sukses──▶ paid
  │                │  └──payment sebagian (bila diizinkan)──▶ partially_paid ──lunasi──▶ paid
  └──cancel──▶ cancelled ◀──cancel── unpaid                     awaiting_payment ──gagal/kedaluwarsa──▶ unpaid
paid ──refund sebagian──▶ partially_refunded ──refund sisa──▶ refunded
```
- `paid` **hanya** di-set server: tunai/paket/poin langsung saat `POST payments`, gateway hanya dari webhook (bukan dari klaim aplikasi).
- `payments_one_pending_gateway` (unique index) mencegah dua QR/VA aktif untuk satu tagihan → `payment_double_guard`.
- Tagihan `paid` atau ada pembayaran `pending` → `POST payments` baru ditolak `payment_double_guard` (dengan `details.paid_at`).
- Setelah `cash_closings` hari itu ada: batal/refund/ubah hanya owner, dan dicatat sebagai koreksi di hari berjalan (`409 cash_closed` untuk kasir).

### 7.3 Booking, cuti, refund, approval

| Objek | Status | Catatan |
|---|---|---|
| Booking | `pending → accepted / proposed / rejected / expired / cancelled` | `expired` oleh job bila tidak direspons atau DP tidak dibayar (`booking_rules.dp_timeout_min`) |
| Cuti | `pending → approved / rejected / cancelled` | Approve → sesi di rentang itu ditandai `needs_action` + notifikasi untuk KS-08 |
| Refund | `requested → approved → processed` / `rejected` | Di bawah batas (`refund_approval_threshold`) langsung `processed` |
| Approval | `pending → approved / rejected` | Tidak bisa dibatalkan; koreksi lewat transaksi baru |

## 8. Aturan bisnis & perhitungan

| Topik | Aturan |
|---|---|
| Nomor pasien | `patient_number_seq` di server; tampil `#0412` (4 digit, lebih panjang bila perlu). Klien tidak pernah membuat nomor |
| Cek ganda | Nama sama (case-insensitive, trigram ≥0,9) + tanggal lahir sama, **atau** HP sama → `409 duplicate_patient` kecuali `force_create=true` |
| Harga | `sessions.price_snapshot` diisi saat sesi dibuat (harga, biaya per titik, tambahan cedera, harga member). Tagihan memakai snapshot, bukan harga saat bayar |
| Urutan potongan | subtotal → harga member → voucher → diskon manual → poin → total (§6.4.4). Disimpan per komponen di `invoices` |
| Diskon manual | > `discount_approval_threshold` (persen **atau** nominal) → `manual_discount_status='pending_approval'` + approval; tagihan tidak bisa dibayar sampai diputuskan |
| Poin | Dapat `floor(dibayar_non_poin / earn_per_rupiah)` saat `paid`; tukar maks `max_redeem_percent` dari total; nilai `point_value`; kedaluwarsa `expiry_days`. Batal/refund → ledger pembalik |
| Paket | Pakai paket = `package_usages` + `sessions_used+1` dalam satu transaksi (`SELECT … FOR UPDATE`). Biaya di luar paket jadi sisa tagihan. Habis → `exhausted`; lewat tanggal → `expired` (job harian) |
| Voucher | Cek aktif, periode, cabang, layanan, minimum, kuota total & per pasien di transaksi yang sama dengan pemakaian |
| Ongkos transport | `round_up(jarak_km) × branches.transport_rate_per_km`; jarak dari koordinat cabang → alamat (haversine; boleh diganti API rute) |
| Check-in | Jarak ≤ `checkin_radius_m` dan akurasi ≤ 100 m; selain itu `422 checkin_out_of_range` kecuali `manual_reason` diisi (tetap tercatat) |
| Terlambat | `now() > scheduled_start + late_threshold_min` dan status masih `scheduled` → `is_late=true` |
| Slot | Jam buka cabang ∩ durasi layanan ∩ terapis (tanpa sesi bentrok, blok, cuti) ∩ ruang (kapasitas). Langkah 15 menit. Dikunci dengan advisory lock per (terapis, tanggal) saat membuat sesi |
| Nomor struk | `STR-{kode cabang}-{5 digit}` dari `receipt_counters` (update … returning dalam transaksi) — berurutan tanpa lompat |
| Nomor tagihan | `INV-{kode}-{yyMM}-{5 digit}` saat `issue` |
| Komisi | Saat sesi `completed`: cari `commission_rules` paling spesifik (terapis+layanan → layanan → umum) dengan `effective_from ≤ tanggal sesi`; dasar = harga layanan setelah potongan member (keputusan workshop). Refund → baris komisi negatif |
| Rekam sesi | Edit oleh pembuat ≤ `session_edit_window_hours` (24); setelahnya addendum. Setiap simpan menulis `session_record_revisions` |
| Ringkasan ke pasien | Tanpa `analysis`. Dikirim via push (app) atau WA (link) |
| Kas tutup | Ditolak bila masih ada pembayaran gateway `pending` hari itu; selisih ≠ 0 wajib catatan + notifikasi owner |

## 9. Sinkron offline (terapis & kasir)

1. **ID dari klien.** Rekam sesi, check-in, pembayaran tunai, dan log latihan dibuat dengan UUID v7 di HP, sehingga entri sama yang dikirim ulang tidak menjadi ganda.
2. **Idempotency-Key.** Setiap item antrean punya kunci tetap. Server menyimpan respons pertama di `idempotency_keys` (24 jam). Kunci sama dengan isi berbeda → `409 idempotency_mismatch`.
3. **Urutan antrean.** Dikirim FIFO per sesi: transisi `start` → `PUT record` → unggah lampiran → transisi `complete`. Lampiran boleh tertinggal tanpa memblokir teks.
4. **Konflik.** `PUT /sessions/{id}/record` membawa `If-Match: <version>`. Versi berbeda → `409 edit_conflict` dengan versi server. Klien menampilkan ST-09; pilihan terapis dikirim ulang dengan versi terbaru. Versi yang kalah disimpan sebagai `conflict_copy` di revisions (tidak ada catatan medis yang hilang).
5. **Waktu.** Klien mengirim `client_updated_at` / `offline_created_at`. Server tetap memakai jam server untuk urutan, waktu klien hanya dicatat.
6. **Bekal offline.** `GET /v1/me/offline-bundle?date=` mengembalikan sesi hari itu, ringkasan pasien, template, area tubuh, dan layanan, cukup untuk TR-01/TR-04/TR-09 tanpa sinyal.
7. **Yang tidak bisa offline:** QRIS, VA, link bayar, booking, dan apa pun yang butuh slot (§8 spec UI). Tunai home visit bisa dicatat offline.

## 10. Pembayaran & gateway

| Metode | Alur API | Selesai bila |
|---|---|---|
| Tunai | `POST /invoices/{id}/payments {method:cash, amount, cash_received}` | langsung `succeeded`; kembalian dihitung server |
| Paket | `{method:package, package_ownership_id}` | langsung; `422 package_empty` bila kuota 0 |
| Poin | `{method:points, points}` | langsung; `422 points_insufficient` |
| QRIS | `{method:qris}` → `qr_string`, `expires_at` (15 menit) | webhook `settlement` → `succeeded`; FE polling `GET /payments/{id}` tiap 5 dtk atau SSE |
| VA | `{method:va, va_bank}` → `va_number` | webhook |
| E-wallet / link bayar | → `payment_url` (WB-02), dikirim WA | webhook |
| Transfer manual | `{method:transfer_manual, bank_name, proof_attachment_id}` → `awaiting_verification` | `POST /payments/{id}/verify` oleh kasir/owner lain |

**Gateway: Tripay** (closed payment). Transaksi dibuat dengan `merchant_ref` = nomor tagihan + id pembayaran, `amount`, `method` (kode channel QRIS/VA/e-wallet), `expired_time` (QRIS 15 menit), dan `signature` = HMAC-SHA256(`merchant_code + merchant_ref + amount`, private key). Respons menyimpan `reference` Tripay → `payments.gateway_ref`, plus `qr_string` / `pay_code` / `checkout_url`.

**Callback** `POST /v1/webhooks/payments/tripay`:
1. Verifikasi header `X-Callback-Signature` = HMAC-SHA256 dari **raw body** dengan private key, dan `X-Callback-Event = payment_status`. Opsional: whitelist IP Tripay.
2. Ambil status ulang lewat API detail transaksi Tripay (jangan percaya isi callback saja). Status `PAID` → succeeded; `EXPIRED`/`FAILED` → expired/failed; `REFUND` → dicatat ke refund.
3. Proses idempoten per `(gateway, gateway_ref)` di satu transaksi: update payment → invoice (`paid_amount`, status) → struk → poin → paket → komisi → notifikasi/outbox.
4. Balas `{"success": true}` setelah tersimpan (Tripay mengulang callback tiap 2 menit, maks 3×, bila tidak). Kegagalan proses internal diulang lewat River.

**Job:** kedaluwarsa QR/VA → `expired` (tagihan kembali `unpaid`), cek ulang status pembayaran `pending` > 2 menit tanpa webhook (`payment_pending_unknown`), tarik riwayat transaksi & saldo merchant Tripay harian untuk rekonsiliasi OW-19 (biaya layanan Tripay dicatat sebagai `mdr`).

Gateway ditetapkan **Tripay**, akun merchant atas nama klinik; dana masuk ke saldo merchant lalu ditarik ke rekening klinik. Kode tetap memakai interface `PaymentGateway` supaya gateway lain bisa ditambah tanpa mengubah modul billing.

## 11. Notifikasi, WhatsApp & push

- Setiap event domain membuat baris `notifications` (in-app, UM-09/PS-17) dan, bila perlu, `message_outbox` (WA/push). Worker River mengirim dengan retry (backoff 1, 5, 30 menit; maks 5×).
- Template WA di `templates (kind='wa_message')` dengan variabel `{nama}`, `{jam}`, `{cabang}`, `{terapis}`, `{link}` (OW-14). Nama template gateway disimpan di `content.gateway_template`.
- Aturan: hormati `notification_prefs` & `quiet_hours` (kecuali jenis terkunci: keamanan, persetujuan, pembayaran). Promo hanya ke `promo_opt_in=true`. Pengingat sejenis maks 1×/7 hari per pasien (cek outbox).
- Jenis notifikasi mengikuti UM-09: `session.created|changed|cancelled|patient_arrived`, `booking.new`, `session.ready_to_bill`, `payment.paid|failed`, `cash.handover_pending`, `approval.new|decided`, `commission.approved`, `leave.decided`, `cash.difference`, `exercise.note_from_patient`, `announcement`, dan (v1.1) `intake.new`, `invoice.issued`, `payment.amount_mismatch`, `reconciliation.mismatch`, `license.expiring`, `auth.revoked`.
- Penyedia WA (mis. Meta Cloud API resmi atau BSP lokal) menunggu workshop. Interface `WhatsAppSender`.

## 12. Storage (Supabase Storage)

| Bucket | Isi | Batas | Path |
|---|---|---|---|
| `clinical` | rontgen, foto, catatan suara | 10 MB/file, 10 file/sesi, suara ≤ 2 menit | `clinical/{patient_id}/{session_id}/{attachment_id}.{ext}` |
| `payments` | bukti transfer | 10 MB | `payments/{invoice_id}/{attachment_id}.{ext}` |
| `exercises` | video latihan | 50 MB | `exercises/{exercise_id}.{ext}` |
| `documents` | PDF struk, ekspor | 20 MB | `documents/{type}/{id}.pdf` |
| `intake` | rontgen dari WB-01 | 10 MB, 3 file | `intake/{submission_id}/{n}.{ext}` |

Alur: `POST /v1/uploads` (cek izin & batas) → signed upload URL 10 menit → klien `PUT` file → `POST /v1/uploads/{id}/complete` (server cek objek ada & ukuran cocok). Unduh selalu lewat `GET /attachments/{id}/url` (signed 5 menit), dan setiap akses rontgen dicatat di audit log.

## 13. Audit log

Wajib dicatat (append-only, trigger menolak UPDATE/DELETE): login sukses/gagal, lihat detail pasien & rontgen, buat/ubah/arsip/gabung pasien, simpan/ubah/hapus rekam sesi, transisi sesi, semua aksi tagihan/pembayaran/refund/diskon, tutup kas, keputusan approval, ekspor (beserta alasan bila memuat kontak), perubahan harga/paket/komisi/staf/template. Field: aktor, aksi, objek, `patient_id` (untuk laporan akses data pasien sesuai UU PDP), perangkat, IP, `request_id`.

## 14. Supabase: setup & operasional

| Hal | Rekomendasi |
|---|---|
| Project | Dua project: `onelotus-staging` dan `onelotus-prod`, region **Singapore (ap-southeast-1)** |
| Skema | Jangan tambahkan `app` ke *Settings → API → Exposed schemas* |
| Koneksi API | Pakai **Supavisor session mode (port 5432)** atau koneksi langsung, dengan pool pgx 10–20. Bila harus transaction mode (6543), matikan prepared statement cache pgx (`default_query_exec_mode=simple_protocol`) |
| Role | `onelotus_api` (sudah dibuat di migration; set password di dashboard). Jangan pakai `service_role` key di aplikasi mobile |
| Migration | `supabase db push` dari folder `supabase/migrations` (CI: staging otomatis, prod manual) |
| Backup | Aktifkan PITR di prod (data medis). Uji restore tiap kuartal |
| Secret | `DATABASE_URL`, `SUPABASE_URL`, `SUPABASE_SERVICE_KEY` (hanya server, untuk Storage), `JWT_PRIVATE_KEY`, `TRIPAY_API_KEY`, `TRIPAY_PRIVATE_KEY`, `TRIPAY_MERCHANT_CODE`, `TRIPAY_BASE_URL` (sandbox/production), `WA_*`, `FCM_CREDENTIALS` |
| Hosting API | Container di region yang sama (mis. Fly.io/Railway/GCP Cloud Run Jakarta/Singapore) atau VPS VELTECH |

## 15. Job terjadwal (River)

| Job | Jadwal | Fungsi |
|---|---|---|
| `outbox.send` | terus | Kirim WA/push dari `message_outbox` |
| `payments.expire` | tiap menit | QR/VA lewat `expires_at` → `expired` |
| `payments.recheck` | tiap 2 menit | Cek status gateway untuk `pending` tanpa webhook |
| `reminders.h1` | 10.00 WIB | Pengingat WA H-1 |
| `followup.h3` | 10.00 WIB | Follow-up 3 hari setelah sesi |
| `alerts.inactive30` | 06.00 WIB | Hitung pasien belum kembali > 30 hari (OW-01) |
| `bookings.expire` | tiap 5 menit | Booking tanpa respons / DP tidak dibayar |
| `cash.handover_overdue` | 08.00 WIB | Kas terapis > 1 hari kerja |
| `packages.expire`, `points.expire` | 00.30 WIB | Ubah status/ledger kedaluwarsa |
| `notifications.cleanup` | harian | Hapus notifikasi > 90 hari |
| `settlement.import` | 07.00 WIB | Tarik laporan settlement gateway (OW-19) |
| `exports.build` | on-demand | Buat PDF/Excel → bucket `documents` |
| `reports.refresh` | tiap 5 menit | Cache angka "hari ini" OW-01 |

## 16. Migrasi dari sistem Laravel lama

| Lama | Baru | Catatan |
|---|---|---|
| `users` (admin/user) | `staff` + `staff_roles` | admin → owner, user → therapist (ubah manual yang ternyata kasir). Hash bcrypt dipakai sampai login pertama |
| `data_pasiens` | `patients` | Nomor lama dipertahankan, sequence dilanjutkan dari nomor tertinggi. HP dinormalisasi ke +62; yang tidak valid → `null` + laporan |
| `perawatan` | `legacy_records` | Baca-saja di "Catatan lama" TR-05. Tidak diubah jadi `session_records` karena tidak ada skala nyeri/area terstruktur |
| `forms` (Google Form) | — | Tidak dimigrasi, digantikan `intake_submissions` |

Skrip: `supabase/scripts/legacy_import.sql`, sudah diuji dengan dump asli `u1581527_lotusdb` (staf 16, pasien 4825, catatan lama 7904). Data bermasalah ditandai di `patients.data_issues`, tidak dibuang (detail & akun keluarga: CHG-08; impor ulang mode delta saat uji coba: CHG-07). Temuan teknis lama yang tertutup di skema baru: cek nomor ganda saat edit (unique + exclude diri), hapus via GET (tidak ada hard delete pasien), lama cedera hilang saat edit (kolom terstruktur), TB/BB dari form kosong (tipe numerik + validasi), HP bocor di ekspor (`include_contacts` + alasan + audit).

## 17. Urutan pengerjaan backend (selaras roadmap)

| Fase | Modul API | Layar yang hidup |
|---|---|---|
| 0 | config, auth staf, me, staf (CRUD dasar), audit log, migrasi data, approvals (reset password) | UM-01…UM-08, UM-11, UM-12, OW-08 |
| 1 | pasien, intake publik, sesi & slot, transisi, rekam sesi, lampiran, home visit (check-in/out), offline bundle, notifikasi, pencarian, cuti/blok, template & area tubuh | TR-01…TR-09, TR-14, KS-01…KS-06, KS-08, OW-02, OW-03, OW-06, WB-01, ST-* |
| 2 | tagihan, pembayaran + webhook, struk, refund, kas, piutang, komisi, booking staf/website, laporan, ekspor, voucher, rekonsiliasi, pengingat massal, WA outbox | KS-07, KS-09…KS-18, TR-10…TR-12, OW-01, OW-04…OW-12, OW-16, OW-18…OW-20, WB-02, WB-03 |
| 3 | auth pasien (OTP), endpoint `/v1/patient/*`, program latihan, poin & referral, multi-cabang penuh | PS-01…PS-20, TR-13, OW-13, OW-15, OW-17 |

Katalog lengkap per endpoint (peran, layar, fase): `docs/api-endpoints.md`.

## 18. Menunggu keputusan workshop (berdampak ke backend)

1. Peran **Admin klinik** dan batas aksesnya.
2. Pembayaran sebagian/utang diizinkan? (`app_config.allow_partial_payment`)
3. Batas diskon & refund yang butuh persetujuan owner.
4. Dasar perhitungan komisi (harga kotor/bersih, home visit, titik tambahan).
5. Aturan poin & referral, masa berlaku paket.
6. DP booking online wajib atau tidak, aturan hangus.
7. Penyedia WhatsApp.
8. Blokir screenshot data medis (flag di config untuk app).
9. Retensi data (audit log, notifikasi, catatan lama) sesuai kebijakan klinik & UU PDP.

10. Penanggung biaya Tripay (`app_config.tripay.fee_bearer`).
11. Model beli putus / berlangganan dan paketnya (`app_config.license`, CHG-05).
12. Cara sinkron saat uji coba: dump harian atau Remote MySQL (CHG-07).
13. Akun staf hasil impor yang sebenarnya kasir.

Semua nilai di atas disimpan di `app_config` agar bisa diubah tanpa deploy.

## 19. Pengujian

- **Kontrak:** `schemathesis run docs/openapi.yaml --base-url=$STAGING` di CI; FE memakai mock server dari OpenAPI (mis. Prism) sebelum API selesai.
- **Database:** test integrasi Go dengan Postgres lokal (`supabase start` atau testcontainers) menjalankan migration yang sama.
- **Kasus wajib:** dua terapis tidak bisa punya >1 sesi berjalan, tagih ganda (`payment_double_guard`), webhook dobel, konflik edit rekam sesi, antrean offline dikirim ulang (idempoten), tutup kas dengan QR pending, refund setelah tutup kas, penyamaran HP untuk terapis, `analysis` tidak bocor ke endpoint pasien.
