# Menu staf versi Laravel — `/v1/klinik/*`

Dipakai aplikasi mobile untuk peran **admin** & **terapis** (sama seperti sistem Laravel lama: admin & user).
Login tetap `POST /v1/auth/staff/login` (token Bearer). Respons sukses `{"data": …}`, gagal `{"error": {code, message, fields}}`.
Bedanya admin vs terapis sama seperti Laravel: hanya admin yang menerima `tlp` (nomor HP pasien) dan membuka `/users`.

| Metode | Path | Laravel | Keterangan |
|---|---|---|---|
| GET | `/v1/klinik/pasien?cari=&page=&per_page=` | `/home` (Data Pasien) | pasien bernomor, nomor terbesar dulu |
| POST | `/v1/klinik/pasien` | Tambah Pasien | `nomor` kosong = nomor terbesar + 1 |
| GET | `/v1/klinik/pasien/{id}` | detail-pasien | `{pasien, pemeriksaan[]}` |
| PUT | `/v1/klinik/pasien/{id}` | edit-pasien | nomor wajib; "Nomor Pasien N sudah ada." (409) |
| DELETE | `/v1/klinik/pasien/{id}` | hapus pasien | diarsipkan (tagihan/pembayaran tetap tercatat) |
| POST | `/v1/klinik/pasien/{id}/pemeriksaan` | tambah-pemeriksaan | `tgl_periksa` kosong = hari ini; `booking_id` opsional |
| GET | `/v1/klinik/pasien/{id}/rontgen` | — | foto rontgen/MRI pasien (unggahan pasien & staf); isi hanya lewat `/v1/attachments/{id}/content` (login staf), tanpa link publik |
| PUT | `/v1/klinik/pasien/{id}/rontgen` | — | staf unggah 1 foto (isi mentah, `Content-Type` = jenis file; JPG/PNG/WEBP/HEIC/PDF, maks. 8 MB), dienkripsi |
| DELETE | `/v1/klinik/pasien/{id}/rontgen/{fileId}` | — | hapus foto yang diunggah staf (unggahan pasien tidak bisa dihapus) |
| GET/PUT/DELETE | `/v1/klinik/pemeriksaan/{id}` | edit/hapus pemeriksaan | |
| GET | `/v1/klinik/rekap?bulan=YYYY-MM` | Rekap Data | |
| GET | `/v1/klinik/export?bulan=YYYY-MM` | Export Excel | `MM-YYYY_data_pasien.xlsx`, kolom sama dengan Laravel |
| GET | `/v1/klinik/formulir` | Formulir (Google Form) | kiriman form web + booking aplikasi yang belum disetujui; yang pakai pembayaran online hanya bila lunas |
| GET | `/v1/klinik/formulir/{id}` | | |
| POST | `/v1/klinik/formulir/{id}/setujui` | tambah pasien dari form | body `{nomor?}`; nomor pasien terbit (bila belum), booking yang menunggu diterima; balikan `{pasien, intake}` untuk Tambah Pemeriksaan |
| POST | `/v1/klinik/formulir/{id}/tolak` | — | body `{alasan}`; hanya kiriman yang belum diterima |
| GET/POST | `/v1/klinik/users` | User Management (admin) | POST `{name, username, password (min 8), role?: terapis/admin}` |
| DELETE | `/v1/klinik/users/{id}` | hapus user | user yang punya riwayat dinonaktifkan |
| PUT | `/v1/klinik/users/{id}/password` | ubah password | `{password}` |

Tabel: `patients` (nomor = `number`, NULL sampai disetujui), `pemeriksaan` (dulu `perawatan` / `sys.legacy_records`),
`bookings.intake/approved_at/approved_by`, `staff` + `staff_roles`.
Migrasi: `db/migrations/20261124_1_menu_laravel.sql` (sudah dijalankan) lalu `20261124_2_nomor_pasien.sql` setelah deploy.

## Pagination, cache, notifikasi
- Daftar `pasien`, `rekap`, `formulir` berhalaman: `?page=&per_page=` → `meta {page, per_page, total}` (rekap juga `total_pasien`).
- Semua GET `/v1/klinik/*` (kecuali export) memberi `ETag`; kirim `If-None-Match` → `304` tanpa isi bila data tidak berubah.
  Aplikasi menyimpan cache 60 detik (tanpa request), lalu revalidasi ETag; perubahan data mengosongkan cache.
- Notifikasi `booking.new` ("Pasien baru booking") ke semua admin & terapis cabang (lonceng `GET /v1/notifications` + push FCM),
  deep link `onelotus://klinik/formulir/{booking_id}`: dikirim saat kiriman masuk Formulir — langsung bila tanpa pembayaran
  online, atau setelah lunas.
