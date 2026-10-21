#!/bin/zsh
# Jalankan One Lotus API di laptop untuk uji (Katalon / aplikasi di HP).
#
#   zsh scripts/dev-lokal.sh            → backend di http://localhost:58090 + Postgres lokal (uji1)
#   zsh scripts/dev-lokal.sh supabase   → backend di http://localhost:58090 + database Supabase dari .env
#   zsh scripts/dev-lokal.sh stop       → matikan backend & database lokal
#
# Database: salinan uji Postgres lokal (port 55432, db uji1) bila ada; kalau tidak ada,
# pakai DATABASE_URL / DB_* dari .env (mis. Supabase). Variabel di .env (Tripay, Fonnte,
# WA_ALLOWLIST, …) ikut terbaca otomatis oleh server.
set -e
cd "${0:A:h}/.."

PORT=${PORT:-58090}
PG_DIR=${PG_DIR:-/private/tmp/claude-501/-Users-user-project-onelotus/6d49ab06-7248-48fc-982f-ab50284be97b/scratchpad/pg/state}
PG_CTL="$PG_DIR/bin/bin/pg_ctl"
PG_DATA="$PG_DIR/data"
LOG=${LOG:-/tmp/onelotus-api.log}

stop() {
  lsof -ti tcp:$PORT | xargs kill 2>/dev/null || true
  [[ -x $PG_CTL ]] && "$PG_CTL" -D "$PG_DATA" stop -m fast 2>/dev/null || true
  echo "Backend & database lokal dimatikan."
}
[[ $1 == stop ]] && { stop; exit 0; }

# 1. Database: `supabase` → langsung ke Supabase dari .env; selain itu Postgres lokal bila ada.
if [[ $1 == supabase ]]; then
  unset DATABASE_URL
  echo "Database : Supabase (DB_* dari .env)"
elif [[ -x $PG_CTL && -d $PG_DATA ]]; then
  if ! "$PG_CTL" -D "$PG_DATA" status >/dev/null 2>&1; then
    "$PG_CTL" -D "$PG_DATA" -o "-p 55432" -l /tmp/onelotus-pg.log start >/dev/null
  fi
  export DATABASE_URL="postgres://postgres:postgres@localhost:55432/uji1?sslmode=disable"
  echo "Database : Postgres lokal (uji1, port 55432)"
else
  echo "Database : dari .env (DATABASE_URL / DB_*) — salinan lokal tidak ditemukan di $PG_DIR"
fi

# 2. Backend.
lsof -ti tcp:$PORT | xargs kill 2>/dev/null || true
export PORT
export JWT_SECRET=${JWT_SECRET:-rahasia-uji}      # hanya untuk lokal; produksi pakai JWT_PRIVATE_KEY
export MOBILE_OTP_DEV_LOG=${MOBILE_OTP_DEV_LOG:-true} # kode OTP pasien ditulis ke log (tes Katalon membacanya)
export PUSH_PROVIDER=${PUSH_PROVIDER:-log}
go build -o /tmp/onelotus-api ./cmd/server
nohup /tmp/onelotus-api > "$LOG" 2>&1 &
for i in {1..40}; do curl -s localhost:$PORT/v1/app/config >/dev/null && break; sleep 0.5; done
curl -s -o /dev/null localhost:$PORT/v1/app/config || { echo "Backend gagal jalan, lihat $LOG"; tail -20 "$LOG"; exit 1; }
echo "Backend  : http://localhost:$PORT  (log: $LOG)"

# 3. Teruskan port ke HP Android yang tercolok (aplikasi memanggil localhost:$PORT).
if command -v adb >/dev/null && adb get-state >/dev/null 2>&1; then
  adb reverse tcp:$PORT tcp:$PORT >/dev/null && echo "HP       : adb reverse tcp:$PORT aktif"
else
  echo "HP       : tidak terdeteksi (colok HP lalu jalankan: adb reverse tcp:$PORT tcp:$PORT)"
fi
echo "Kode OTP pasien: grep 'OTP pasien' $LOG | tail -1"
