# Postman — One Lotus API v1

Dibuat otomatis dari `docs/openapi.yaml`: `python3 tools/postman.py` (butuh `pip install pyyaml`). Jalankan ulang setiap spec berubah.

## Pakai
1. Import `OneLotus-API-v1.postman_collection.json` (dan opsional `OneLotus-Lokal.postman_environment.json`).
2. Variabel collection `baseUrl` default `http://localhost:58090`; `username`/`password` default akun demo.
3. **Staf:** `Sistem & autentikasi → POST /v1/auth/staff/login` — `staffToken` & `staffRefresh` tersimpan otomatis.
   Ganti `username` (demo.owner / demo.kasir / demo.terapis / demo.semua) untuk peran lain.
4. **Pasien:** isi `patientPhone` & `patientPassword`, lalu `POST /v1/auth/patient/login`. Belum punya akun: `POST /v1/auth/patient/otp` (purpose `register`), salin kode OTP dari WA ke body
   `POST /v1/auth/patient/register` — `patientToken` tersimpan otomatis. Endpoint `/v1/patient/*` memakai token ini.
5. Id (patientId, sessionId, invoiceId, serviceId, branchId, …) terisi otomatis dari request daftar (GET) atau
   pembuatan (POST). Bisa juga diisi manual di tab Variables.
6. `Idempotency-Key` diisi `{{$guid}}` otomatis. `X-Branch-Id` & `If-Match` ada tapi nonaktif (centang bila perlu).
7. Field opsional yang boleh null tidak dimasukkan ke body contoh — tambahkan sendiri bila perlu.

Folder **Tambahan (di luar spec)** berisi rute chi biasa: token QR intake, tagihan per sesi, foto bukti transfer,
SSE `/v1/events`, dan refresh token pasien.
