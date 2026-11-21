# One Lotus API (alur Laravel)

Backend Go untuk aplikasi mobile One Lotus. Fitur dan struktur database **mengikuti sistem Laravel lama**
(`../referensiaja/laravel`): hanya dua peran, **admin** dan **user (terapis)**.

| Menu Laravel | Endpoint |
|---|---|
| Login | `POST /v1/login` → `{token, user}` · `POST /v1/logout` · `GET /v1/me` |
| Data Pasien | `GET /v1/pasien?cari=&page=&per_page=` · `GET /v1/pasien/{id}` (+ pemeriksaan) |
| Tambah / Edit / Hapus Pasien | `POST /v1/pasien` · `PUT /v1/pasien/{id}` · `DELETE /v1/pasien/{id}` |
| Pemeriksaan | `POST /v1/pasien/{id}/perawatan` · `GET`/`PUT`/`DELETE /v1/perawatan/{id}` |
| Rekap Data | `GET /v1/rekap?bulan=YYYY-MM` |
| Export Excel | `GET /v1/export?bulan=YYYY-MM` → `MM-YYYY_data_pasien.xlsx` (kolom sama dengan `PasienExport`) |
| Formulir | `GET /v1/formulir` · `POST /v1/formulir/{id}/tambah-pasien` · publik: `POST /v1/formulir` (dari Next.js `../formulir-pasien`) |
| User Management (admin) | `GET`/`POST /v1/users` · `DELETE /v1/users/{id}` · `PUT /v1/users/{id}/password` |

Aturan yang dibawa dari Laravel:
- Nomor HP pasien hanya terlihat oleh admin (`@role('admin')`).
- Nomor pasien kosong = nomor terbesar + 1, dan nomor yang sudah ada ditolak ("Nomor Pasien N sudah ada.").
- Hapus pasien juga menghapus pemeriksaan & penanda formulirnya.
- User baru selalu berperan `user`, dengan password minimal 8 karakter.
- Password memakai bcrypt, jadi password akun Laravel lama tetap berlaku.
- Waktu disimpan UTC tanpa zona (Laravel `app.timezone = UTC`).

Respons sukses: `{"data": ...}`. Respons gagal: `{"error": {"message": "...", "fields": {...}, "code": "..."}}`.
Login memakai token gaya Sanctum (`Authorization: Bearer {id}|{token}`, tabel `personal_access_tokens`).

## Database

- `db/schema.sql`: skema lengkap (tabel Laravel + `personal_access_tokens` + `form_pendaftaran`), dengan RLS aktif.
- `scripts/laravel_dump_to_pg.py <dump.sql> <out.sql>`: mengubah dump MySQL Laravel menjadi INSERT Postgres.
  Hasilnya berisi data pasien, jadi jangan di-commit.
- `db/hapus_tabel_lama.sql`: menghapus tabel sistem lama (booking/kasir/owner/pasien, schema `sys`).
  Tabel Laravel tidak disentuh.

## Menjalankan

```bash
# .env: DB_PASSWORD (+ DB_USER/DB_HOST/DB_PORT) atau DATABASE_URL, PORT=8080, opsional CORS_ORIGIN & TOKEN_DAYS (90)
go run ./cmd/server
go test ./...
```

Docker: `docker build -t onelotus-api .`, lalu jalankan dengan env yang sama.
