#!/usr/bin/env bash
# Nightly restore check on the VM (cron, 03:15 IST, after the 02:45 backup).
# Restores the newest backup into a scratch database and compares it with the
# live data. When off-site copies are set up it restores the OFF-SITE copy
# (downloaded and decrypted), which proves that copy is usable, and records an
# "offsite-backup" check (also failing while off-site copies are not set up). The result appears on the admin Health page as the
# "backup-restore" check; a failure also opens an incident, which alerts the
# admins like any failing health check. Run by hand any time:
#   bash /opt/siliconics/siliconia_backend/deploy/vm/restore-check.sh
set -uo pipefail
ROOT=/opt/siliconics
DIR="$ROOT/backups"
PSQL=(docker exec -i siliconics-postgres-1 psql -U siliconia -v ON_ERROR_STOP=1 -qtA)
q() { "${PSQL[@]}" -d "$1" -c "$2" </dev/null; }
TABLES="accounts orders sub_orders order_items payments refunds products variants ledger_entries electron_lots audit_log"

check() { # $1 = check name, $2 = true|false, $3 = milliseconds, $4 = error text ('' when fine)
  local name="$1" err="NULL"
  [ -n "$4" ] && err="'$(printf %s "$4" | sed "s/'/''/g")'"
  q siliconia "INSERT INTO synthetic_runs (id, check_name, ok, latency_ms, error) VALUES (gen_random_uuid(), '$name', $2, $3, $err)"
  if [ "$2" = true ]; then
    q siliconia "UPDATE incidents SET resolved_at = now() WHERE check_name = '$name' AND resolved_at IS NULL"
  else
    q siliconia "WITH i AS (INSERT INTO incidents (id, check_name, last_error) VALUES (gen_random_uuid(), '$name', $err) ON CONFLICT DO NOTHING RETURNING id)
      INSERT INTO outbox (id, topic, key, payload) SELECT gen_random_uuid(), 'health.incident_opened', '$name',
        jsonb_build_object('check', '$name', 'error', $err) FROM i"
  fi
  echo "$(date -u +%FT%TZ) $name ok=$2 ${3}ms ${4}"
}
record() { check backup-restore "$@"; }

# Age in hours of a dump from its name (siliconics-YYYYMMDD-HHMM.sql.gz...).
age_from_name() {
  local ts; ts=$(basename "$1" | sed -E 's/^siliconics-([0-9]{8})-([0-9]{2})([0-9]{2}).*/\1 \2:\3/')
  echo $(( ( $(date +%s) - $(date -u -d "$ts" +%s 2>/dev/null || echo 0) ) / 3600 ))
}
offsite() { bash "$ROOT/siliconia_backend/deploy/vm/run.sh" offsite "$@"; }

latest=$(ls -1t "$DIR"/siliconics-*.sql.gz 2>/dev/null | head -1)
if [ -z "$latest" ]; then record false 0 "No backup file found in $DIR"; exit 1; fi

# Prefer the off-site copy: download and decrypt the newest nightly dump.
# "dated" is the name that carries the dump's time; the download has none.
offsite_problem="" offsite_file="" dated="$latest"
trap 'rm -f "$DIR/restore-check.offsite.sql.gz"' EXIT # never leave a decrypted copy
key=$(offsite latest daily 2>/dev/null); rc=$?
if [ "$rc" = 3 ]; then
  offsite_problem="Off-site backup is not set up (OFFSITE_S3_* in .env): a lost server loses everything"
elif [ "$rc" != 0 ] || [ -z "$key" ]; then
  offsite_problem="No off-site copy found"
else
  offsite_file="$DIR/restore-check.offsite.sql.gz"
  if offsite get "$key" > "$offsite_file" 2>/dev/null && gzip -t "$offsite_file" 2>/dev/null; then
    [ "$(age_from_name "$key")" -le 26 ] || offsite_problem="Newest off-site nightly copy is $(age_from_name "$key") hours old"
    fkey=$(offsite latest frequent 2>/dev/null) || true
    if [ -z "$fkey" ] || [ "$(age_from_name "$fkey")" -gt 1 ]; then
      offsite_problem="${offsite_problem:+$offsite_problem; }No off-site 15-minute copy from the last hour"
    fi
    latest="$offsite_file" dated="$key"
  else
    offsite_problem="Could not download or decrypt the off-site copy $key"
    rm -f "$offsite_file"; offsite_file=""
  fi
fi
age_h=$(age_from_name "$dated")
if [ "$age_h" -gt 26 ]; then record false 0 "Newest backup is ${age_h} hours old: the nightly backup is not running"; exit 1; fi

q siliconia "DROP DATABASE IF EXISTS restore_check" && q siliconia "CREATE DATABASE restore_check" || { record false 0 "Could not create the scratch database"; exit 1; }
start=$(date +%s%N)
if ! gunzip -c "$latest" | "${PSQL[@]}" -d restore_check >/dev/null 2>"$DIR/restore-check.err"; then
  ms=$(( ($(date +%s%N) - start) / 1000000 ))
  q siliconia "DROP DATABASE IF EXISTS restore_check"
  record false "$ms" "Restore failed: $(head -c 300 "$DIR/restore-check.err")"; exit 1
fi
ms=$(( ($(date +%s%N) - start) / 1000000 ))

# The live database only grows between the backup and this check (records are
# kept; retention deletes only short-lived data), so a restored table larger
# than the live one, or an empty accounts table, means the backup is wrong.
problems=""
for t in $TABLES; do
  live=$(q siliconia "SELECT count(*) FROM $t") || { problems="$problems $t: unreadable live;"; continue; }
  restored=$(q restore_check "SELECT count(*) FROM $t") || { problems="$problems $t: missing in backup;"; continue; }
  [ "$restored" -le "$live" ] || problems="$problems $t: backup has $restored rows, live has $live;"
done
[ "$(q restore_check 'SELECT count(*) FROM accounts')" -gt 0 ] || problems="$problems accounts: empty in backup;"
q siliconia "DROP DATABASE IF EXISTS restore_check"
rm -f "$DIR/restore-check.err"
[ -n "$offsite_file" ] && rm -f "$offsite_file"
if [ -n "$offsite_problem" ]; then check offsite-backup false 0 "$offsite_problem"
elif [ -n "$problems" ]; then check offsite-backup false "$ms" "The off-site copy restored but does not match live data"
else check offsite-backup true "$ms" ""; fi

if [ -n "$problems" ]; then record false "$ms" "Backup does not match live data:$problems"; exit 1; fi
record true "$ms" ""
