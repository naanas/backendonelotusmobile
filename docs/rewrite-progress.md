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

Urutan cutover: 007 → 008 → `laravel_import.py` dump → 009 → 010. Belum dijalankan di Supabase.

## Backend
Stack: chi + oapi-codegen (strict) + pgx + sqlc. `go generate`: lihat `internal/http/api/oapi.yaml`, `sqlc.yaml`.

| Fase | Modul | Status |
|---|---|---|
| fondasi | config, apperr, JWT EdDSA, argon2id+bcrypt, middleware (auth, versi, maintenance, ganti password), stub 501 | ✓ |
| 0 | app/config, auth staf (+deteksi refresh dicuri), me, devices, notif settings, notifikasi, staf, approvals (reset password, cuti), audit | ✓ diuji manual; sisa: search (butuh modul pasien/sesi) |
| 1 | pasien, intake, sesi & slot, transisi, rekam sesi, lampiran, home visit, offline bundle, cuti/blok, template, area tubuh | — |
| 2 | tagihan, pembayaran Tripay, kas, komisi, booking, laporan | — |
| 3 | auth pasien, /v1/patient/*, latihan, poin | — |

## Flutter (onelotusmobile)
| Bagian | Status |
|---|---|
| Lapisan data ke kontrak baru (JWT+refresh, error envelope, UUID, status baru) | — |

## Catatan teknis
- Handler: `internal/http/h_*.go` (method pada `Server`), service per modul `internal/<modul>/service.go`.
  Endpoint baru: implementasikan method di `Server`; yang belum ada otomatis 501 (`api.StrictUnimplemented`).
- Generate: `oapi-codegen -config internal/http/api/oapi.yaml docs/openapi.yaml && go run ./tools/genstub`;
  `sqlc generate` (skema `db/schema.sql` = bagian tabel dari 007 + 010).
- Ringkas kontrak endpoint: `tools/opsummary.py <prefix>` (butuh pyyaml).
- Website lama (gin) dipasang di `/api`; paket JWT admin website dipindah ke `internal/webauth`.
