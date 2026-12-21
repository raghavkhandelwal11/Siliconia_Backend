#!/usr/bin/env bash
# Installs the backup schedule (run as root; bootstrap.sh runs it, and it is
# safe to run again after an update): sudo bash deploy/vm/cron.sh <owner>
set -euo pipefail
OWNER="${1:?usage: cron.sh <user that owns /opt/siliconics>}"
ROOT=/opt/siliconics
LOG="$ROOT/backups/backup.log"
mkdir -p "$ROOT/backups" && chown "$OWNER" "$ROOT/backups"
cat > /etc/cron.d/siliconics-backup <<CRON
# Database dump every 15 minutes, a nightly one with files (T8.1, T8.2, T8.4)
*/15 * * * * $OWNER bash $ROOT/siliconia_backend/deploy/vm/backup.sh frequent >> $LOG 2>&1
15 21 * * * $OWNER bash $ROOT/siliconia_backend/deploy/vm/backup.sh daily >> $LOG 2>&1
CRON
echo "45 21 * * * $OWNER bash $ROOT/siliconia_backend/deploy/vm/restore-check.sh >> $LOG 2>&1" > /etc/cron.d/siliconics-restore-check
chmod 644 /etc/cron.d/siliconics-backup /etc/cron.d/siliconics-restore-check
rm -f /usr/local/bin/siliconics-backup # old copy; cron now runs the script from the checkout
echo "backup schedule installed for $OWNER"
