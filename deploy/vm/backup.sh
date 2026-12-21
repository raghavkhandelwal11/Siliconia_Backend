#!/usr/bin/env bash
# PostgreSQL backups on the VM (cron, see cron.sh), copied off the server:
#   backup.sh daily      21:15 UTC: dump kept 7 nights here and 30 days off-site,
#                        plus uploaded files (product images, KYC documents)
#   backup.sh frequent   every 15 minutes: dump kept 2 hours here and 48 hours
#                        off-site, so a lost server loses at most 15 minutes
# Off-site copies are encrypted (see internal/offsite) and need OFFSITE_S3_* in
# .env; without them the dumps stay on this server only and the admin Health
# page shows the off-site check failing. Restore: docs/oracle-setup.md, "Restore".
set -euo pipefail
mode="${1:-daily}"
ROOT=/opt/siliconics
BACK="$ROOT/siliconia_backend"
ENVF="$BACK/deploy/compose/.env"
val() { grep "^$1=" "$ENVF" | tail -1 | cut -d= -f2-; }
case "$mode" in
  daily) DIR="$ROOT/backups"; keep=7 ;;
  frequent) DIR="$ROOT/backups/frequent"; keep=8 ;;
  *) echo "usage: backup.sh daily|frequent" >&2; exit 2 ;;
esac
mkdir -p "$DIR"
exec 9>"$ROOT/backups/.lock"; flock -w 600 9 # one dump at a time
name="siliconics-$(date -u +%Y%m%d-%H%M).sql.gz"
file="$DIR/$name"
docker exec siliconics-postgres-1 pg_dump -U "$(val POSTGRES_USER)" --clean --if-exists "$(val POSTGRES_DB)" | gzip > "$file.part"
mv "$file.part" "$file"
ls -1t "$DIR"/siliconics-*.sql.gz | tail -n +$((keep + 1)) | xargs -r rm --
echo "$(date -u +%FT%TZ) backup $mode $(du -h "$file" | cut -f1) $file"

offsite() { bash "$BACK/deploy/vm/run.sh" offsite "$@"; }
set +e
offsite push-dump "$mode" "$name" < "$file"
rc=$?
set -e
if [ "$rc" = 3 ]; then
  echo "$(date -u +%FT%TZ) off-site: not set up, the dump is on this server only"
  exit 0
elif [ "$rc" != 0 ]; then
  echo "$(date -u +%FT%TZ) off-site: upload FAILED (exit $rc)"
  exit 1
fi
if [ "$mode" = daily ]; then
  if [ "$(val STORAGE_DRIVER)" = disk ]; then
    offsite sync-files /data/media
  else
    echo "$(date -u +%FT%TZ) files are in S3 storage ($(val STORAGE_ENDPOINT)), not copied by this script"
  fi
  offsite prune
fi
