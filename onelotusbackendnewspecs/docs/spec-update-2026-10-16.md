# Pembaruan spec: Proposal Mitra v2 (16 Okt 2026)

Dokumen ini adalah **delta**: semua yang dijanjikan di PDF "One Lotus Mobile, Proposal & UI" (43 halaman) yang belum ada atau berbeda dari `backend-spec.md` v1.0. Setiap perubahan (CHG-xx) memuat janji di PDF, aturan teknis, dampak ke API/DB, kriteria selesai, dan tugas sprint terkait.

**Urutan kebenaran bila ada yang bertabrakan:** dokumen ini → `backend-spec.md` → `openapi.yaml`.

**Status:**
- ✅ Sudah ada di repo.
- 🔧 Sudah ada migration/config, kode Go belum.
- 📝 Baru di spec. `tools/gen_api.py` dan kode belum diubah.

| ID | Topik | Bab PDF | Status | Fase |
|---|---|---|---|---|
| CHG-01 | Tagihan terbit otomatis, pasien bisa bayar dari aplikasinya | 07-B, 07-C | 🔧 config · 📝 API | 2 (kasir), 3 (pasien) |
| CHG-02 | Pembayaran Tripay diperketat | 06 lanjutan, 07-C | 🔧 tabel callback · 📝 API | 2 |
| CHG-03 | Kontrol keamanan yang dijanjikan ke mitra | 06 | 📝 | 0–3 |
| CHG-04 | Peta tubuh anatomi (rekam sesi) | 03, lampiran UI | ✅ skema · 📝 kontrak | 1 |
| CHG-05 | Lisensi: beli putus vs berlangganan, gating fitur per paket | 08, 09 | 🔧 config · 📝 API | 0 |
| CHG-06 | Ekspor seluruh data klinik | 09 | 📝 | 2 |
| CHG-07 | Transisi: dua sistem jalan bersama saat uji coba | 01, 02 | 🔧 config · 📝 skrip | 1 |
| CHG-08 | Data asli sistem existing + akun keluarga | 01 | 🔧 migration | 0 / 3 |
| CHG-09 | Web publik bagian dari alur pasien + notifikasi baru | 07-A, lampiran | 📝 | 1–2 |
| CHG-10 | Kontrak FE ikut Go; fitur FE yang belum ada masuk skema | — | 🔧 migration · 📝 API | 0–2 |

Migration baru: `20261016000100_legacy_alignment.sql` (data lama, akun keluarga) dan `20261016000200_proposal_v2_config.sql` (config lisensi/Tripay, tabel `payment_callbacks`, harga per cabang, addon, membership, komisi paket, token link bayar). Keduanya sudah diuji di PostgreSQL 16 bersama migration lama.

---

## CHG-01 · Tagihan terbit otomatis & pasien bayar sendiri

**Janji di PDF (07-B, 07-C):**
- Saat sesi selesai, tagihan dibuat dari pricelist dan langsung muncul di aplikasi pasien.
- Pasien membuka tagihan, memilih QRIS/VA/e-wallet, memakai poin, lalu membayar dari m-banking di HP yang sama.
- Kasir ikut melihat status Lunas tanpa perlu menagih ulang.

**Aturan**
1. **Tagihan terbit langsung.** Bila `app_config.auto_issue_invoice = true`, transisi `complete` membuat tagihan langsung berstatus `unpaid`, dengan nomor `INV-…` dari §8. Pengecualiannya, tagihan tetap `draft` bila:
   - ada komponen yang menunggu persetujuan, atau
   - sesi itu home visit dengan biaya transport yang belum terhitung.
2. **Kasir masih bisa mengubah tagihan `unpaid`** (voucher, diskon manual, item tambahan) selama belum ada pembayaran `pending`. Bila sudah ada pembayaran pending → `409 payment_double_guard`. Total dihitung ulang server, dan setiap perubahan masuk audit log. Pasien yang sedang membuka tagihan menerima versi baru, ditandai lewat `invoices.version`/ETag.
3. **Notifikasi `invoice.issued`** dikirim ke pasien lewat push (bila punya akun aplikasi) atau WhatsApp berisi link bayar WB-02 (bila tidak).
4. **Pasien membayar sendiri:** `POST /v1/patient/invoices/{id}/pay` (sudah ada, PS-09).
   - Wajib `Idempotency-Key`.
   - `method` + `channel` (kode channel Tripay dari CHG-02) + `use_points`.
   - **Nominal tidak pernah dikirim klien**: server memakai sisa tagihan setelah poin.
5. **Kepemilikan tagihan.** Pasien hanya boleh membayar tagihan miliknya atau milik anggota keluarga yang tertaut (CHG-08). Selain itu → `404 not_found`.
6. **Status realtime:**
   - Pasien: polling `GET /v1/payments/{id}` tiap 5 detik, atau SSE `/v1/events` (`payment.updated`).
   - Kasir: notifikasi `payment.paid` ke peran kasir di cabang itu, dan daftar KS-10 terbarui lewat SSE.
7. **Pasien dan kasir membuat QR untuk tagihan yang sama di waktu yang sama** → yang kedua mendapat `409 payment_double_guard` dengan `details.pending_payment` (metode, kedaluwarsa, siapa yang membuat). Kasir boleh membatalkan QR pasien lewat `POST /v1/payments/{id}/cancel` (✅ sudah ada). Pembayaran ditandai `cancelled` lokal. Bila callback lunas datang belakangan untuk pembayaran yang sudah dibatalkan, pembayaran tetap dicatat (uang sudah masuk): tagihan jadi `paid` bila belum lunas, atau kelebihan dicatat sebagai refund yang harus diproses + notifikasi owner.

**API (📝 ubah `tools/gen_api.py`)**
- `OnlinePaymentRequest`: tambah `channel: string` (wajib, harus ada di `app_config.tripay.channels`). `va_bank`/`ewallet` dihapus karena digantikan `channel`.
- `GET /v1/payment-channels`: untuk staf & pasien. Isinya channel aktif (kode, nama, ikon, biaya bila `fee_bearer=customer`, minimum/maksimum nominal). Server cache 1 jam dari API `merchant/payment-channel` Tripay, lalu disaring dengan config.
- `Invoice`: tambah `can_pay_online: bool` dan `pending_payment: PaymentResult|null`.

**Selesai bila (uji integrasi):**
- `complete` menghasilkan tagihan `unpaid` dengan nomor.
- Pasien bayar QRIS di sandbox Tripay → callback → tagihan `paid` → kasir menerima notifikasi.
- Pasien lain → 404.
- Klien mengirim `amount` → diabaikan.
- Dua QR bersamaan → 409.

Sprint: BE-026…BE-030 (tagihan & pembayaran), BE-04x (endpoint pasien), FE kasir KS-10, FE pasien PS-09.

---

## CHG-02 · Keamanan pembayaran Tripay

**Janji di PDF (06 lanjutan):**
- Dana tidak lewat aplikasi.
- Data bank pasien tidak disimpan.
- Lunas hanya dari sumber resmi.
- Anti bayar ganda.
- Harga dihitung server.
- Pemisahan tugas.
- Tutup kas terkunci.
- Rekonsiliasi harian.
- Struk berurutan.
- Kunci rahasia hanya di server.

Sebagian besar sudah ada di backend-spec §7.2, §8, dan §10. Tambahan wajibnya:

1. **Simpan setiap callback** ke `app.payment_callbacks` (🔧 tabel sudah ada) sebelum diproses.
   - Isinya: payload mentah, hasil verifikasi tanda tangan, dan `outcome`.
   - Callback dengan tanda tangan salah tetap disimpan (`rejected_signature`), lalu dibalas `401` tanpa diproses.
2. **Verifikasi tanda tangan:**
   - HMAC-SHA256 atas **byte body mentah**, dibaca sebelum JSON di-decode.
   - Bandingkan dengan `hmac.Equal` (constant-time).
   - Wajib `X-Callback-Event: payment_status`.
   - Bila `app_config.tripay.ip_allowlist` tidak kosong, IP di luar daftar → tolak.
3. **Cocokkan 3 hal sebelum `paid`:**
   - `merchant_ref` ada di `payments`.
   - `reference` = `payments.gateway_ref`.
   - `total_amount` (atau `amount_received` + biaya bila `fee_bearer=merchant`) = nominal pembayaran.

   Bila tidak cocok → `outcome = amount_mismatch`/`unknown_ref`, **tidak** ditandai lunas, notifikasi `payment.amount_mismatch` ke owner.
4. **Cek ulang status** lewat `GET transaction/detail?reference=` sebelum menulis (sudah di §10). Bila Tripay tidak bisa dihubungi → simpan sebagai `pending`, job `payments.recheck` mencoba lagi, lalu balas `{"success": true}` agar Tripay tidak mengulang tanpa henti.
5. **Idempoten:** callback kedua untuk `(gateway, gateway_ref)` yang sudah `succeeded` → `outcome = duplicate`, balas sukses, tanpa efek samping.
6. **Masa berlaku dari config:**
   - QRIS: `qris_expiry_min` (15).
   - VA: `tripay.va_expiry_min`.
   - E-wallet: `tripay.ewallet_expiry_min`.
   - Kirim sebagai `expired_time` (unix) ke Tripay.
7. **Biaya layanan:** `tripay.fee_bearer` (`merchant`/`customer`, keputusan workshop).
   - `customer` → biaya ditampilkan di layar pembayaran dan dicatat terpisah. Pendapatan klinik tidak berubah.
   - `merchant` → biaya dicatat di `mdr` saat rekonsiliasi.
8. **Rekonsiliasi harian** (`settlement.import` 07.00 WIB):
   - Tarik transaksi Tripay H-1 lalu cocokkan per `reference`.
   - Selisih (ada di Tripay tapi tidak di sistem, nominal beda, status beda) → baris di laporan OW-19 + notifikasi `reconciliation.mismatch` ke owner.
9. **Secret:** `TRIPAY_*` hanya ada di env server.
   - Aplikasi Flutter tidak boleh berisi API key apa pun selain base URL API.
   - CI menjalankan `gitleaks` atau grep sederhana untuk mencegah key ikut ter-commit.
10. **Penarikan dana** dilakukan owner di dashboard Tripay. Sistem tidak punya fitur tarik dana (sengaja), sehingga tidak ada jalur uang keluar dari aplikasi.

**Selesai bila (uji):**
- Tanda tangan salah → 401 dan tersimpan.
- Callback dobel → satu kali efek.
- Nominal beda → tidak lunas dan owner dapat notifikasi.
- Tripay timeout saat cek ulang → recheck job melunasi.
- Tutup kas ditolak saat masih ada QR pending (§8).

---

## CHG-03 · Kontrol keamanan (Bab 06), dari janji ke implementasi

Setiap baris di bawah adalah klaim di PDF yang **harus benar** sebelum rilis. QA-00x memeriksa daftar ini.

| Janji di PDF | Implementasi | Sisi | Cara uji |
|---|---|---|---|
| Salah 5× akun terkunci | §4: `locked_until` 5 menit, `423` | BE | uji integrasi |
| Sesi berakhir otomatis | access 15 menit, refresh 30 hari; app minta PIN setelah 5 menit di background | BE+FE | manual |
| Ganti password mengeluarkan perangkat lain | cabut `auth_sessions` lain | BE | uji integrasi |
| PIN / sidik jari / wajah | `local_auth`; PIN di secure storage (hash); salah 5× → hapus token & DB lokal | FE | manual |
| Terapis hanya melihat pasien yang ditanganinya | filter `patients.read` ◐ di query, bukan di FE | BE | uji: terapis A ambil pasien terapis B → 404 |
| HP & alamat disamarkan | serializer §5 | BE | uji: token terapis → `phone=null`, `phone_masked` |
| Analisa internal tidak tampil di aplikasi pasien | `analysis` dibuang di serializer untuk token pasien | BE | uji kontrak: tidak ada field `analysis` di `/v1/patient/*` |
| Rontgen hanya terapis & owner | `attachments.xray.read` | BE | uji: token kasir → 403 |
| Semua koneksi HTTPS | API hanya TLS ≥1.2, HSTS; Android `usesCleartextTraffic=false`, iOS ATS default | BE+FE | `curl -v`, MobSF |
| Database & file terenkripsi | enkripsi at-rest bawaan Supabase (AES-256) | infra | dokumentasi |
| Token di brankas aman HP | `flutter_secure_storage` (Keystore/Keychain); **tidak** di SharedPreferences | FE | MobSF + review kode |
| File medis privat, link 5 menit, dicatat | bucket privat, signed URL 300 dtk, audit `attachment.view` | BE | uji: URL dibuka setelah 6 menit → 400 |
| Audit log tidak bisa diubah, termasuk oleh admin | trigger tolak UPDATE/DELETE; role `onelotus_api` hanya `INSERT, SELECT` | DB | uji: `update app.audit_logs` sebagai onelotus_api → error |
| HP hilang: data offline hanya hari itu, terhapus saat keluar | offline bundle hanya `date=today`; logout/401 `auth_invalid` → hapus sqflite + secure storage; data offline > 24 jam dibuang saat app dibuka | FE | manual |
| Owner keluarkan akun dari semua perangkat, 1 ketukan | 📝 `POST /v1/staff/{id}/sign-out-all` (cabut semua `auth_sessions` + push `auth.revoked`); `deactivate` juga melakukannya | BE+FE | uji integrasi |
| Backup harian + pemulihan titik waktu | Supabase PITR di prod; uji restore tiap kuartal (dicatat di runbook) | infra | OPS |
| Server di Asia Tenggara | Supabase & API di Singapore | infra | — |
| Persetujuan per versi kebijakan | `consents.policy_version`; versi naik → pasien diminta setuju ulang saat login (`403 consent_required` di `/v1/patient/*` selain consent) | BE | uji |
| Pasien minta salinan data | 📝 `POST /v1/patient/data-export` → job membuat PDF/JSON (tanpa `analysis`) → link via WA/app, berlaku 24 jam, audit | BE | uji |
| Pasien hapus akun | sudah ada (PS-20); akun dihapus, rekam medis tetap disimpan sesuai retensi klinik, ditandai `deleted_at` | BE | uji |
| Ekspor kontak wajib alasan | `include_contacts` + `reason` + audit (sudah ada) | BE | uji |
| Uji keamanan sebelum rilis | OWASP ZAP baseline ke staging, MobSF ke APK/IPA, checklist MASVS-L1 & ASVS-L2 (bagian yang relevan) | QA | laporan per rilis |
| Kunci rahasia hanya di server | lihat CHG-02 no. 9 | BE+FE | gitleaks di CI |

**Tambahan teknis (tidak disebut eksplisit di PDF, tapi diperlukan agar klaimnya benar):**
- **Rate limit per IP + per subjek:**
  - Login: 10/menit.
  - OTP: §4.
  - Endpoint publik: 30/menit.
  - Webhook tidak dibatasi.
- **Header keamanan:** `Strict-Transport-Security`, `X-Content-Type-Options: nosniff`. CORS hanya untuk domain web intake/booking.
- **Build rilis Flutter:** `--obfuscate --split-debug-info`. Tidak ada `print`/log yang memuat data pasien.
- **Blokir screenshot (`FLAG_SECURE`) di layar rekam medis:** flag `app_config.secure_screens` (keputusan workshop §18 no. 8).

Error baru: `403 consent_required`.

---

## CHG-04 · Peta tubuh anatomi

**Janji di PDF:** rekam sesi memakai ilustrasi anatomi tubuh. Terapis mengetuk otot/area. Area treatment berwarna biru, area penenang berwarna oranye, dan chip ringkasan ditampilkan (mis. "Penenang: punggung atas").

**Sudah ada:**
- `body_areas` (22 kode slug ilustrasi, mis. `deltoids`, `lower-back`, `upper-back`, `trapezius`).
- `session_body_areas (area_code, side, mode)` dengan enum `side ∈ l|r|c` (kiri/kanan/tengah) dan `mode ∈ treated|calming`.

**Kontrak (📝 pastikan di gen_api):**
- `SessionRecord.body_areas: [{code, side, mode}]`.
- FE repo saat ini memakai string `"slug:side"` di `treated_areas`/`calming_areas`. Konversi dilakukan di **FE** (CHG-10), bukan API.
- Pemetaan dari string FE: `deltoids:right` → `{code:'deltoids', side:'r'}`, `:left` → `l`, area tanpa sisi (mis. `lower-back`) → `c`. Area yang ditandai di kedua sisi dikirim sebagai dua baris (`l` dan `r`).
- Validasi server: `code` harus ada di `body_areas` dan aktif. Pasangan `(code, side, mode)` tidak boleh ganda. Minimal 1 area `treated` saat `complete` (§7.1).
- Ringkasan ke pasien boleh berisi nama area (`body_areas.name`) dan mode. Tidak ada field analisa.
- Grafik nyeri: `PatientOverview.pain_trend` (✅ sudah ada, gabungan semua area). 📝 Tambah parameter `?area=<code>` di `GET /v1/patients/{id}/overview` untuk menyaring sesi yang menyentuh area itu.

---

## CHG-05 · Lisensi & paket (beli putus vs berlangganan)

**Janji di PDF (08, 09):**
- **Beli putus** per fase: aplikasi dan source code milik klinik.
- **Berlangganan:**

| Paket | Isi | Batas staf | Platform | Harga |
|---|---|---|---|---|
| Dasar | Fase 0–1 | 5 staf | Android | Rp750 rb/bulan |
| Bisnis | + Fase 2 | 10 staf | Android | Rp1,2 jt/bulan |
| Lengkap | + Fase 3 | staf tak terbatas | Android & iOS | Rp1,5 jt/bulan |

- Cabang tambahan Rp500 rb/bulan.
- Data milik klinik dan bisa diekspor kapan saja, termasuk saat berhenti berlangganan.

Satu codebase melayani dua model. Bedanya hanya di `app_config.license` (🔧 sudah di-seed):
```json
{"model":"purchase|subscription","plan":"dasar|bisnis|lengkap","max_staff":5,
 "extra_branches":0,"valid_until":"2027-10-31","grace_days":14}
```

**Pemetaan fitur → paket minimum** (sama dengan fase, jadi beli putus Fase 0–1 = `dasar`, +Fase 2 = `bisnis`, +Fase 3 = `lengkap`):

| Fitur (`feature`) | Modul / prefix API | Paket minimum |
|---|---|---|
| `core` | auth, me, staff, approvals, config, audit, patients, intake, sessions, slots, records, attachments, home visit, offline bundle, notifications, legacy records, body areas, templates | dasar |
| `billing` | invoices, payments, receipts, refunds, cash, receivables, payment-channels, webhook | bisnis |
| `packages` | packages, membership, vouchers | bisnis |
| `messaging` | WA outbox (struk, pengingat H-1, follow-up, pengingat massal) | bisnis |
| `commissions` | commissions | bisnis |
| `reports` | reports, exports (kecuali `full_dataset`), dashboard OW-01, reconciliation | bisnis |
| `booking_web` | `/v1/public/bookings`, booking staf | bisnis |
| `patient_app` | `/v1/auth/patient/*`, `/v1/patient/*` | lengkap |
| `exercises` | program latihan, video | lengkap |
| `loyalty` | poin & referral | lengkap |
| `multi_branch` | cabang > 1 | sesuai `extra_branches` (semua paket) |

**Aturan**
1. **Middleware `RequireFeature(f)`** dipasang per grup route. Paket tidak mencakup fitur → `403 plan_feature_unavailable` (`details.feature`, `details.required_plan`).
   - Webhook Tripay **tidak** diblokir, supaya pembayaran yang sudah berjalan tetap tercatat.
2. **Batas staf.** Membuat/mengaktifkan staf saat jumlah staf aktif ≥ `max_staff` (null = tak terbatas) → `403 plan_limit_reached`. Hal yang sama berlaku untuk cabang aktif > `1 + extra_branches`.
3. **Masa berlaku (hanya `subscription`):**
   - Mulai H-14 sebelum `valid_until`: notifikasi `license.expiring` ke owner.
   - Lewat `valid_until + grace_days`: **mode baca-saja**. Semua tulis → `402 subscription_inactive`. Pengecualiannya, tetap jalan:
     - login, `/me`, `/app/config`;
     - baca data;
     - webhook;
     - `POST /v1/exports {type: full_dataset}` (CHG-06).

     Data tidak pernah dikunci dari pemiliknya.
4. **`GET /v1/app/config` dan `GET /v1/me`** mengembalikan `license: {model, plan, features[], max_staff, staff_used, valid_until, read_only}`. FE menyembunyikan menu yang fiturnya tidak ada (bukan menampilkan lalu menolak) dan menampilkan banner saat `read_only`.
5. **Siapa yang mengubah lisensi:**
   - Hanya VELTECH, lewat SQL/migration atau endpoint ops `PUT /v1/ops/license` dengan header `X-Ops-Key` (secret terpisah, bukan JWT staf). Tidak ada di aplikasi.
   - Setiap perubahan → audit log `license.changed`.
6. **Aplikasi pasien & iOS:** paket di bawah `lengkap` → endpoint pasien 403. Rilis iOS adalah urusan distribusi, bukan gating API.

Error baru: `403 plan_feature_unavailable`, `403 plan_limit_reached`, `402 subscription_inactive`.

Sprint: tambahkan **BE-047 Lisensi & gating fitur** (1 hari, Sprint 1, bergantung BE-005) dan **FE-025 Menu ikut lisensi + banner baca-saja** (0,5 hari).

---

## CHG-06 · Ekspor seluruh data klinik

**Janji di PDF (09):** "Data milik klinik dan bisa diekspor kapan saja, termasuk saat berhenti berlangganan."

- `ExportRequest.report` ditambah `full_dataset`.
- Hanya owner. Tidak butuh `from`/`to`.
- `include_contacts` selalu true, `reason` wajib.
- Job `exports.build` membuat ZIP berisi:
  - CSV per tabel: pasien, kunjungan/sesi, rekam sesi (lengkap, termasuk analisa), catatan lama, tagihan, pembayaran, paket, poin, staf (tanpa hash password), komisi, kas;
  - `attachments.csv` (daftar file + path);
  - `README.txt` (penjelasan kolom).
- File lampiran tidak ikut ZIP (bisa besar). `GET /v1/exports/{id}` mengembalikan juga link unduh lampiran per batch (signed 24 jam).
- ZIP disimpan di bucket `documents`, link berlaku 24 jam, dan dihapus otomatis setelah 7 hari.
- Audit `export.full_dataset` + notifikasi ke semua owner (supaya ekspor diam-diam terlihat).
- Tetap berjalan dalam mode baca-saja (CHG-05).

---

## CHG-07 · Transisi: sistem existing dan aplikasi jalan bersama

**Janji di PDF (02):**
1. Fase 0: data dipindah, dan sistem existing tetap dipakai.
2. Uji coba 2 terapis + 1 kasir selama 2 minggu, dengan dua sistem berjalan bersama.
3. Semua staf pindah.
4. Web lama menjadi arsip baca-saja.

**Keputusan teknis: sinkron SATU ARAH, dari sistem existing ke aplikasi.** Sinkron dua arah tidak dibangun.

Alasannya:
- Selama uji coba, staf lain masih menginput di web lama, sedangkan staf uji coba memakai aplikasi.
- Data aplikasi (rekam terstruktur, tagihan) tidak punya tempat di skema lama.
- Membalik arah hanya menambah risiko data dobel.

1. `legacy_import.sql` dibuat **bisa dijalankan ulang (mode delta)**:
   - Pasien baru di lama (`legacy_id` belum ada) → insert dengan aturan yang sama.
   - Pasien yang sudah ada:
     - update field kontak/identitas **hanya bila** `patients.updated_at` masih sama dengan saat impor terakhir (belum disentuh di aplikasi);
     - bila sudah diubah di aplikasi → jangan timpa, tambahkan `data_issues` `legacy_conflict`.
   - `perawatan` baru → `legacy_records` (`on conflict (id) do nothing` sudah ada).
   - Simpan waktu jalan ke `app_config.legacy_sync.last_run_at`.
2. **Cara jalan:**
   - **Opsi A (disarankan, tanpa akses jaringan ke Hostinger):** ekspor dump harian dari cPanel → `tools/load_mysql_dump.py` → `legacy_import.sql`, dijalankan manual atau oleh cron di mesin VELTECH.
   - **Opsi B:** Remote MySQL Hostinger dibuka untuk IP server API, lalu job River `legacy.sync` membaca langsung tiap 15 menit. Butuh driver MySQL di Go dan whitelist IP.
3. **Aturan untuk staf uji coba:** pasien yang ditangani di aplikasi tidak lagi diinput di web lama. Tagihan/pembayaran hanya ada di aplikasi (web lama memang tidak punya fiturnya).
4. **Cutover:**
   - Sinkron terakhir.
   - Akun web lama diubah ke read-only (cabut peran tulis di Spatie, atau middleware read-only di sistem existing).
   - `legacy_sync.enabled=false`.
   - Schema `legacy` di Supabase di-`DROP` setelah rekonsiliasi akhir.

Sprint: perluas BE-007 (+0,5 hari, mode delta) dan tambahkan **OPS-006 Cutover & arsip web lama** (0,5 hari, setelah uji coba).

---

## CHG-08 · Data asli sistem existing & akun keluarga

Hasil uji dengan dump asli `u1581527_lotusdb` (16 Okt 2026):

| Item | Hasil |
|---|---|
| Staf | 16/16 |
| Pasien | 4825/4825 |
| Catatan lama | 7904 diimpor (16 yatim dilewati) |
| Bermasalah, ditandai di `patients.data_issues` (tidak dibuang) | `phone_invalid` 247, `phone_missing` 198, `possible_duplicate` 173, `duplicate_number` 36, `name_short` 26, `birth_date_invalid` 17 |

Perubahan skema (🔧 `20261016000100_legacy_alignment.sql`):
- `birth_date` boleh null.
- Nama minimal 1 huruf.
- `legacy_number`.
- `data_issues text[]`.
- `patient_account_links`.

**API (📝):**
- **Front desk:**
  - `GET /v1/patients?issue=phone_invalid|…` (filter).
  - `GET /v1/patients/data-issues/summary` (jumlah per jenis).
  - Saat pasien diubah, server menghapus tanda yang sudah tidak berlaku. Contoh: HP valid → `phone_invalid` hilang.
  - Layar: badge "Data perlu dilengkapi" di detail pasien, dan tindakan "Lengkapi" saat check-in.
- **Kedatangan:** `arrive` ditolak bila `birth_date` null (§7.1 "data belum lengkap") → `422 validation` dengan `fields.birth_date`.
- **Akun keluarga** (satu nomor HP, banyak pasien):
  - `GET /v1/patient/profiles` → daftar pasien tertaut (`relation`).
  - Header `X-Patient-Id` memilih profil aktif untuk semua `/v1/patient/*`. Tanpa header → pasien utama.
  - Profil di luar `patient_account_links` → `404`.
  - Menautkan anggota keluarga:
    - lewat front desk: `POST /v1/patients/{id}/account-links {phone, relation}`;
    - atau oleh pasien sendiri: `POST /v1/patient/profiles/link {number, birth_date}`, maksimal 3× gagal, seperti §4.
  - Login OTP pertama: semua pasien dengan HP yang sama **tidak** otomatis tertaut. Hanya yang lolos verifikasi tanggal lahir (mencegah satu nomor lama membuka data orang lain).
- `agama` tidak dimigrasi (minimisasi data). Peran kasir hasil impor diubah manual.

---

## CHG-09 · Web publik di alur pasien + notifikasi baru

**Di PDF:** WB-01 (intake QR), WB-02 (link bayar), dan WB-03 (booking website) tidak lagi dipisah. Ketiganya adalah langkah dalam alur pasien.

Tidak ada perubahan API (tetap `/v1/public/*`). Yang berubah:
- **Jenis notifikasi baru** (tambahkan ke §11 dan enum di gen_api bila ada):
  - `intake.new` → kasir cabang;
  - `invoice.issued` → pasien;
  - `payment.amount_mismatch` → owner;
  - `reconciliation.mismatch` → owner;
  - `license.expiring` → owner;
  - `auth.revoked` → perangkat staf.
- **Setelah intake diproses** (`/v1/intake/{id}/process`):
  - WA ke pasien berisi nomor pasien.
  - Bila ada sesi terjadwal → push `session.created` ke terapis (07-A).
- **Link WB-02** memakai token sekali pakai per tagihan (`invoices.public_token`, acak 32 byte, berlaku sampai tagihan lunas/batal), bukan id tagihan.

---

## CHG-10 · Kontrak FE ↔ BE: FE yang menyesuaikan

Repo Flutter (`naanas/onelotusmobile`) masih memakai bentuk yang berbeda dari `openapi.yaml`. **Keputusan: kontrak Go adalah acuan**, dan FE disesuaikan di FE-001/FE-002.

| Hal | FE sekarang | Kontrak (acuan) |
|---|---|---|
| Amplop error | `{code, message, errors, ref}` | `{"error": {code, message, fields, details, ref}}` |
| Status sesi | `awaiting_confirmation, running, done, unpaid, paid` | `pending_confirmation, in_progress, completed` (status bayar ada di tagihan, bukan sesi) |
| Status tagihan | `pending, pending_verify, partial, failed, expired, refund_partial, refund_full` | `draft, unpaid, awaiting_payment, partially_paid, paid, cancelled, partially_refunded, refunded` (status per pembayaran di `payments.status`) |
| Gender | `L` / `P` | `male` / `female` (label "L/P" hanya di UI) |
| Area tubuh | `"slug:side"` | `{code, side, mode}` (CHG-04) |
| Simpan rekam | `PUT /v1/session-records/{id}` + `base_version` | `PUT /v1/sessions/{id}/record` + `If-Match` |

**Fitur di FE yang belum ada di kontrak.** Skema sudah ditambahkan di `20261016000200_proposal_v2_config.sql`; API/gen_api menyusul di tugas sprint terkait:
- **Membership tahunan:** `packages.kind='membership'`, `session_count=0`, `discount_percent` (mis. 10). Selama `package_ownerships` membership aktif, potongan % masuk langkah "harga member" di urutan potongan §8 (bila layanan punya `member_price`, pakai yang lebih menguntungkan pasien).
- **Harga layanan per cabang:** `service_branches.price` / `member_price` (null = harga pusat `services`). Harga yang dipakai disalin ke `sessions.price_snapshot` seperti biasa (BE-010).
- **Item tambahan tagihan** (Infrared, Kinesio tape): `services.kind='addon'`, ditambahkan terapis/kasir sebagai `invoice_items.kind='addon'`. Addon tidak muncul di pilihan layanan saat membuat jadwal.
- **Komisi "Sesi dari paket":** `commission_scope='package_session'`. Untuk sesi yang dibayar paket, aturan ini dipakai bila ada; bila tidak, aturan `service`.
- **Password sementara staf via WhatsApp:** reset password → WA berisi password sementara + `must_change_password`.

Nomor pasien **per cabang** (`#B-0088`) **tidak** diikuti. Nomor tetap global (melanjutkan nomor lama, maks 6048), dan kode cabang hanya prefiks tampilan bila multi-cabang aktif.

---

## Ringkasan error baru

| HTTP | `code` | Dari |
|---|---|---|
| 403 | `consent_required` | CHG-03 |
| 403 | `plan_feature_unavailable` | CHG-05 |
| 403 | `plan_limit_reached` | CHG-05 |
| 402 | `subscription_inactive` | CHG-05 |

## Ringkasan endpoint baru / berubah (untuk `tools/gen_api.py`)

| Endpoint | CHG | Fase |
|---|---|---|
| `GET /v1/payment-channels` | 01, 02 | 2 |
| `OnlinePaymentRequest.channel`, `Invoice.can_pay_online`, `Invoice.pending_payment` | 01 | 2–3 |
| `POST /v1/staff/{id}/sign-out-all` | 03 | 0 |
| `POST /v1/patient/data-export` | 03 | 3 |
| `?area=` di `GET /v1/patients/{id}/overview` | 04 | 1 |
| `license` di `/app/config` & `/me`, `PUT /v1/ops/license` | 05 | 0 |
| `ExportRequest.report = full_dataset` | 06 | 2 |
| `GET /v1/patients?issue=`, `GET /v1/patients/data-issues/summary` | 08 | 1 |
| `GET /v1/patient/profiles`, `POST /v1/patient/profiles/link`, `POST /v1/patients/{id}/account-links`, header `X-Patient-Id` | 08 | 3 |

## Masih menunggu keputusan (tambahan ke backend-spec §18)

10. Penanggung biaya Tripay: `tripay.fee_bearer` (merchant/customer).
11. Model yang dipilih klinik (beli putus atau berlangganan) dan paketnya → isi `license`.
12. Cara sinkron saat uji coba: Opsi A (dump harian) atau B (Remote MySQL).
13. Akun staf hasil impor yang sebenarnya kasir.
