# Postman — One Lotus API v1 (All 173+ Endpoints + Dupay PG)

## File yang Di-import ke Postman
1. **Collection**: `docs/postman/OneLotus-API-v1.postman_collection.json`
2. **Environment Lokal (`localhost:8081`)**: `docs/postman/OneLotus-Lokal.postman_environment.json`
3. **Environment Production (`Render`)**: `docs/postman/OneLotus-Render.postman_environment.json`

---

## Variabel Environment yang Sudah Dikonfigurasi Otomatis
- `baseUrl`: `http://localhost:8081` (Lokal) atau `https://backendonelotusmobile.onrender.com` (Render)
- `username` / `password` (Staf Demo): `demo.owner` / `Sip123456` (bisa diganti `demo.kasir` atau `demo.terapis`)
- `patientPhone` / `patientPassword`: `082131077460` / `Sip123456`
- `branchId`: `00000000-0000-0000-0001-000000000001` (Klinik Pusat Malang)
- `serviceId`: `00000000-0000-0000-0003-000000000001` (Fisioterapi Muskuloskeletal)
- `therapistId`: `00000000-0000-0000-0002-000000000003` (Dimas Prasetyo)
- `roomId`: `00000000-0000-0000-0001-000000000101` (Ruang Terapi 1)
- `packageId`: `00000000-0000-0000-0004-000000000001` (Paket Pemulihan 6 Sesi)
- `dupayBaseUrl`: `http://localhost:8080`
- `dupayApiKey`: `pk_a02fe1ea-8f01-4b38-80a4-1cd6be4164b0`
- `dupaySecretKey`: `sk_cbadd7ba-d5dc-4f00-a21c-bc5d5f2d825f`

---

## Urutan Test End-to-End (Pasien Booking → Langsung Hit PG Dupay)
1. **Login / Register Pasien** (Folder **Sistem & autentikasi**):
   - Jika sudah punya akun: jalankan **`POST /v1/auth/patient/login`** → `{{patientToken}}` otomatis tersimpan.
   - Jika belum punya akun:
     1. **`POST /v1/auth/patient/otp`** (`purpose: "register"`)
     2. **`POST /v1/auth/patient/otp/verify`** (masukkan `code` OTP dari WA → `{{verificationToken}}` otomatis tersimpan)
     3. **`POST /v1/auth/patient/register`** (`{{patientToken}}` otomatis tersimpan)
     4. **`POST /v1/patient/register`** (daftarkan profil pasien baru)
     5. **`POST /v1/patient/consent`** (setujui kebijakan privasi)
2. **Buat Booking Klinik (Auto-Confirm & Auto-Invoice)** (Folder **Aplikasi pasien**):
   - Jalankan **`POST /v1/patient/bookings`** (`location_type: "clinic"`).
   - Script Test otomatis menyimpan `{{bookingId}}`, `{{sessionId}}`, dan `{{invoiceId}}` (dari `data.dp_invoice.id`).
3. **Langsung Bayar via Payment Gateway Dupay** (Folder **Aplikasi pasien**):
   - Jalankan **`POST /v1/patient/invoices/:id/pay`** (body `{"method": "qris"}` atau `{"method": "va", "va_bank": "bca"}`).
   - Backend OneLotus akan langsung menembak Dupay (`POST /v1/charge`) dan menyimpan `{{paymentId}}` serta `{{dupayTransactionId}}`.
4. **Simulasi Webhook Lunas dari Dupay** (Folder **Tambahan & Dupay Webhook**):
   - Jalankan **`POST /v1/webhooks/payments/dupay — Simulasi Callback Lunas dari Dupay`**.
   - Pre-request script otomatis menghitung `X-Dupay-Signature` (`HMAC-SHA256(raw_body, dupaySecretKey)`).
