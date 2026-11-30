#!/usr/bin/env bash
# Nightly restore check on the VM (cron, 03:15 IST, after the 02:45 backup).
# Restores the newest backup into a scratch database and compares it with the
# live data. The result appears on the admin Health page as the
# "backup-restore" check; a failure also opens an incident, which alerts the
# admins like any failing health check. Run by hand any time:
#   bash /opt/siliconics/siliconia_backend/deploy/vm/restore-check.sh
set -uo pipefail
ROOT=/opt/siliconics
DIR="$ROOT/backups"
PSQL=(docker exec -i siliconics-postgres-1 psql -U siliconia -v ON_ERROR_STOP=1 -qtA)
q() { "${PSQL[@]}" -d "$1" -c "$2" </dev/null; }
TABLES="accounts orders sub_orders order_items payments refunds products variants ledger_entries electron_lots audit_log"

record() { # $1 = true|false, $2 = milliseconds, $3 = error text ('' when fine)
  local err="NULL"
  [ -n "$3" ] && err="'$(printf %s "$3" | sed "s/'/''/g")'"
  q siliconia "INSERT INTO synthetic_runs (id, check_name, ok, latency_ms, error) VALUES (gen_random_uuid(), 'backup-restore', $1, $2, $err)"
  if [ "$1" = true ]; then
    q siliconia "UPDATE incidents SET resolved_at = now() WHERE check_name = 'backup-restore' AND resolved_at IS NULL"
  else
    q siliconia "WITH i AS (INSERT INTO incidents (id, check_name, last_error) VALUES (gen_random_uuid(), 'backup-restore', $err) ON CONFLICT DO NOTHING RETURNING id)
      INSERT INTO outbox (id, topic, key, payload) SELECT gen_random_uuid(), 'health.incident_opened', 'backup-restore',
        jsonb_build_object('check', 'backup-restore', 'error', $err) FROM i"
  fi
  echo "$(date -u +%FT%TZ) restore-check ok=$1 ${2}ms ${3}"
}

latest=$(ls -1t "$DIR"/siliconics-*.sql.gz 2>/dev/null | head -1)
if [ -z "$latest" ]; then record false 0 "No backup file found in $DIR"; exit 1; fi
age_h=$(( ( $(date +%s) - $(stat -c %Y "$latest") ) / 3600 ))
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

if [ -n "$problems" ]; then record false "$ms" "Backup does not match live data:$problems"; exit 1; fi
record true "$ms" ""
