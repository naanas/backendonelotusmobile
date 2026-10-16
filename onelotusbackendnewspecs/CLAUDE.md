# One Lotus API — konteks untuk Claude Code

Backend Go untuk aplikasi One Lotus (staf, pasien, web intake). Database & storage: Supabase (Postgres, schema `app`).

## Sumber kebenaran
- `docs/spec-update-2026-10-16.md` — delta v1.1 dari proposal mitra (CHG-01…CHG-10). **Baca dulu**; mengalahkan backend-spec bila bertabrakan.
- `docs/backend-spec.md` — arsitektur, konvensi, auth, izin (§5), error (§6), state machine (§7), aturan bisnis (§8),
  sinkron offline (§9), pembayaran (§10), job (§15), urutan fase (§17).
- `docs/openapi.yaml` — kontrak FE↔BE. JANGAN edit manual: ubah `tools/gen_api.py` lalu `python3 tools/gen_api.py`.
- `supabase/migrations/` — skema DB. Perubahan skema = file migration baru (jangan ubah file lama yang sudah di-push).
- Spec UI (repo Flutter): `onelotus-mobile-ui-enhancement.md` — ID layar (TR-04, KS-10, …) dipakai di kontrak.

## Stack (dikunci)
Go 1.23+, chi v5, oapi-codegen (strict server), pgx v5 + sqlc, River (job queue di Postgres), argon2id (+ verifikasi bcrypt
lama), JWT EdDSA, slog JSON, Supabase Storage via signed URL. Aplikasi tidak pernah bicara langsung ke Supabase.

## Aturan kerja
- Struktur: `internal/<modul>/{service.go,handler.go}`; handler tidak menulis SQL; transaksi di service.
- Semua error lewat paket `platform/errors` dengan kode di backend-spec §6 + `ref` (OL-XXXX) di log.
- Uang int64 rupiah; waktu UTC; HP E.164 (+62).
- Endpoint tulis yang dipakai antrean offline / pembayaran wajib dukung `Idempotency-Key` (tabel `idempotency_keys`).
- Rekam sesi pakai `If-Match`/`version`; konflik → 409 `edit_conflict` + versi server.
- Status `paid` hanya dari server (tunai/paket/poin) atau webhook gateway terverifikasi.
- `analysis` rekam sesi tidak boleh keluar ke token pasien / peran tanpa `records.read_full`.
- Setiap aksi di backend-spec §13 tulis audit log.
- Nilai yang menunggu workshop (§18) baca dari `app_config`, jangan hardcode; tandai `// TODO(workshop)`.
- Setelah mengubah kode: `go vet ./... && go test ./...`; setelah mengubah kontrak: generate ulang + `python3 tools/check_api.py <schema-oas-3.0.yaml>`.

## Lokal
- `supabase start` lalu `supabase db reset` (menjalankan migrations + seed).
- `DATABASE_URL=postgresql://postgres:postgres@127.0.0.1:54322/postgres?search_path=app`
