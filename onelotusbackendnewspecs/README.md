# onelotus-backend — paket spesifikasi

| Path | Isi |
|---|---|
| `docs/backend-spec.md` | Spesifikasi backend Go + Supabase (mulai dari sini) |
| `docs/openapi.yaml` | Kontrak API OpenAPI 3.0 (176 endpoint) |
| `docs/api-endpoints.md` | Katalog endpoint per modul, peran, layar, fase |
| `supabase/migrations/` | Skema database + data awal (diuji di PostgreSQL 16) |
| `supabase/scripts/legacy_import.sql` | Impor data Laravel lama (jalankan manual, cek kolom bertanda VERIFIKASI) |
| `tools/gen_api.py` | Generator OpenAPI + katalog |
| `tools/check_api.py` | Validasi OpenAPI terhadap skema resmi 3.0 |
| `CLAUDE.md` | Konteks untuk Claude Code di repo backend |

Generate kode:
- Go server: `oapi-codegen -generate types,chi-server,strict-server -package api docs/openapi.yaml > internal/http/api/api.gen.go`
- Dart/Flutter: `openapi-generator-cli generate -i docs/openapi.yaml -g dart-dio -o packages/onelotus_api`
- Mock untuk FE sebelum API jadi: `npx @stoplight/prism-cli mock docs/openapi.yaml`
