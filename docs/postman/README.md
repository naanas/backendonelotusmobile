# Postman Collection — OneLotus API v1 (End-to-End Sequential Flow)

Koleksi Postman lengkap untuk **178 endpoint unik (182 langkah berurutan `001`–`182`)** backend OneLotus Mobile, disusun secara kronologis dari awal registrasi pasien, booking + bayar instan via **Dupay Payment Gateway**, kedatangan di kasir, tindakan & rekam medis SOAP oleh terapis, penutupan kas, hingga manajemen & laporan **Owner**.

---

## File yang Tersedia

1. **[OneLotus-API-v1.postman_collection.json](./OneLotus-API-v1.postman_collection.json)**
   - Berisi **182 request berurutan (`001` s/d `182`)** dengan nama bahasa Indonesia yang jelas + label role (`[PASIEN]`, `[KASIR]`, `[TERAPIS]`, `[OWNER]`, `[UMUM]`, `[WEBHOOK DUPAY]`).
   - Dilengkapi **auto-script (`Tests` & `Pre-request`)** untuk menyimpan token login, ID booking, ID sesi, ID tagihan, kode bayar Dupay, dan menghitung header `X-Dupay-Signature` secara otomatis.
2. **[OneLotus-Lokal.postman_environment.json](./OneLotus-Lokal.postman_environment.json)**
   - Environment untuk server lokal (`http://localhost:8080`) + kredensial **Dupay Merchant** (`pk_a02fe1ea-...` & `sk_cbadd7ba-...`).
3. **[OneLotus-Render.postman_environment.json](./OneLotus-Render.postman_environment.json)**
   - Environment untuk server staging/production Render (`https://onelotus.onrender.com`).

---

## Urutan End-to-End (`001` – `182`)

### `01 · [PASIEN] Registrasi, OTP, Login & Onboarding` (`001` – `017`)
- `001` Cek kesehatan server (`GET /healthz`)
- `002` Ambil konfigurasi aplikasi publik (`GET /v1/app-config`)
- `003` Kirim kode OTP WhatsApp untuk daftar akun baru (`POST /v1/patient/auth/otp/send`)
- `004` Verifikasi kode OTP WhatsApp (`POST /v1/patient/auth/otp/verify`) → otomatis menyimpan `{{verificationToken}}`
- `005` Buat akun pasien baru (`POST /v1/patient/auth/register`) → otomatis menyimpan `{{patientToken}}` & `{{patientRefreshToken}}`
- `006` Lengkapi data diri pasien (`POST /v1/patient/onboarding/profile`)
- `007` Hubungkan akun dengan rekam medis lama klinik (`POST /v1/patient/onboarding/link-record`)
- `008` – `009` Cek & setujui surat persetujuan tindakan medis / Informed Consent (`GET` & `POST /v1/patient/consent`)
- `010` – `011` Login pasien (`POST /v1/patient/auth/login`) & perbarui token (`POST /v1/patient/auth/refresh`)
- `012` – `017` Profil pasien, CRUD alamat Home Visit, dan lupa/reset password

### `02 · [PASIEN] Pilih Layanan, Booking & Bayar Instan (Dupay PG)` (`018` – `032`)
- `018` Beranda aplikasi pasien (`GET /v1/patient/home`) → otomatis menyimpan `{{branchId}}`
- `019` Katalog layanan terapi & paket (`GET /v1/patient/services`) → otomatis menyimpan `{{serviceId}}` & `{{packageId}}`
- `020` Cek slot jadwal & terapis yang tersedia (`GET /v1/patient/slots`)
- `021` **Buat booking terapi klinik** (`POST /v1/patient/bookings`) → sesi langsung `confirmed`, invoice otomatis terbit, dan otomatis menyimpan `{{bookingId}}`, `{{sessionId}}`, `{{invoiceId}}`
- `022` Lihat daftar tagihan pasien (`GET /v1/patient/invoices`)
- `023` Lihat rincian tagihan sebelum bayar (`GET /v1/patient/invoices/:id`)
- `024` **Bayar tagihan instan via Dupay PG (QRIS / VA)** (`POST /v1/patient/invoices/:id/pay`) → memanggil Dupay Orchestrator `/v1/charge` & menyimpan `{{paymentId}}` + `{{dupayTransactionId}}`
- `025` Cek status pembayaran realtime (`GET /v1/patient/payments/:id/status`)
- `026` **Simulasi callback lunas dari Dupay Orchestrator** (`POST /v1/webhooks/payments/dupay`) → otomatis menghitung HMAC-SHA256 `X-Dupay-Signature` menggunakan `{{dupaySecretKey}}`
- `027` – `032` Cek kuitansi digital & unduh PDF, daftar booking, ubah jadwal (reschedule), dan batalkan booking

### `03 · [KASIR / FRONT DESK] Kedatangan, Booking Masuk & Data Pasien` (`033` – `051`)
- `033` **Login sebagai Kasir / Front Desk (`demo.kasir`)** (`POST /v1/auth/login`) → otomatis memperbarui `{{staffToken}}`
- `034` – `035` Profil staf kasir & pencarian cepat global
- `036` – `040` Daftar booking masuk (khususnya Home Visit: terima, tawarkan jadwal pengganti, atau tolak)
- `041` Lihat daftar jadwal sesi klinik hari ini (`GET /v1/sessions`)
- `042` **Konfirmasi pasien telah tiba di klinik (`arrive`)** (`POST /v1/sessions/:id/transition`)
- `043` – `051` Cek duplikasi pasien, daftar & registrasi pasien walk-in baru, buat sesi langsung, dan pindah jadwal/terapis

### `04 · [TERAPIS] Pelaksanaan Sesi, Rekam Medis SOAP, Home Visit & Latihan` (`052` – `086`)
- `052` **Login sebagai Terapis (`demo.terapis`)** (`POST /v1/auth/login`) → otomatis memperbarui `{{staffToken}}`
- `053` – `056` Paket data offline harian, ringkasan klinis pasien, riwayat terapi & catatan terapis sebelumnya
- `057` **Mulai sesi terapi (`start`)** (`POST /v1/sessions/:id/transition`)
- `058` – `060` Daftar titik anatomi tubuh, buka & **simpan rekam medis SOAP (`PUT /v1/sessions/:id/record`)**
- `061` – `066` Unggah foto/rontgen terenkripsi, unduh file terenkripsi/dekripsi, hapus lampiran, dan lihat histori revisi rekam medis
- `067` **Selesaikan sesi terapi (`complete`)** (`POST /v1/sessions/:id/transition`)
- `068` Kirim ringkasan hasil terapi ke aplikasi pasien (`POST /v1/sessions/:id/summary/send`)
- `069` – `073` Master gerakan latihan mandiri & kirim program latihan rumah (Home Exercise Program) ke pasien
- `074` – `077` Operasional Home Visit (Check-in GPS, Check-out GPS, Checklist peralatan, Setor tunai Home Visit ke Kasir)
- `078` – `086` Komisi terapis, jadwal mingguan, blokir jam istirahat, dan pengajuan cuti/izin

### `05 · [KASIR] Tagihan Sesi, Pembayaran Klinik, Tutup Kas & Piutang` (`087` – `111`)
- `087` – `093` Lihat tagihan sesi, buat tagihan paket/manual, validasi voucher, perbarui diskon, terbitkan & batalkan tagihan
- `094` – `098` Catat pembayaran langsung di kasir, kirim link bayar WA, verifikasi bukti transfer manual, kirim kuitansi WA
- `099` – `102` Pengajuan & proses refund, serta terima setoran tunai Home Visit dari terapis
- `103` – `107` Pratinjau & proses **Tutup Kas Harian (Cash Closing)** beserta riwayatnya
- `108` – `111` Daftar piutang pasien (hutang belum lunas) & kirim pengingat tagihan WA

### `06 · [PASIEN] Pasca-Terapi: Riwayat Sesi, Latihan Mandiri, Paket & Poin` (`112` – `119`)
- `112` – `113` Lihat riwayat sesi terapi selesai & baca ringkasan catatan terapis
- `114` – `115` Lihat program latihan mandiri di rumah & catat progres latihan selesai
- `116` – `117` Lihat kuota paket terapi aktif & beli paket terapi baru
- `118` – `119` Cek saldo poin loyalitas & kode referral, serta ajukan penghapusan akun

### `07 · [OWNER] Pengaturan Klinik, Master Data, Komisi, Laporan & Approval` (`120` – `162`)
- `120` **Login sebagai Owner (`demo.owner`)** (`POST /v1/auth/login`) → otomatis memperbarui `{{staffToken}}`
- `121` – `127` Ringkasan bisnis harian & laporan detail (Pendapatan, Kunjungan, Performa Terapis, Retensi Pasien, Paket, Poin)
- `128` – `130` Daftar & putuskan persetujuan (Approval diskon, refund, cuti terapis, gerakan latihan baru)
- `131` – `134` Rekap komisi seluruh terapis, setujui (approve), dan tandai komisi sudah dibayar (mark paid)
- `135` – `138` Rekonsiliasi pencairan dana Payment Gateway (Settlement), ekspor laporan PDF/Excel, dan log audit keamanan
- `139` – `141` Kampanye pesan broadcast ke pasien
- `142` – `162` Pengaturan klinik & Master Data (Cabang, Ruangan, Staf, Layanan, Paket, Aturan Komisi, Voucher, Aturan Poin, Template Pesan, Pengumuman, Pulihkan & Gabungkan Rekam Medis Pasien)

### `08 · [UMUM] Notifikasi, Perangkat, Keamanan Staf & Realtime SSE` (`163` – `182`)
- `163` – `169` Token perangkat FCM, pengaturan & kotak masuk notifikasi (Staf & Pasien)
- `170` – `171` Stream event realtime (SSE `/v1/events`) & webhook status pengiriman WhatsApp
- `172` – `182` Keamanan akun staf (Ganti password login pertama, lupa password staf, perbarui token staf, ubah password, dan logout)
