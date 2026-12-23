#!/usr/bin/env bash
# Runs a backend command on the VM with the right Compose files and image:
#   run.sh demo                                   # demo store, 12 categories, a launch
#   run.sh photos apply < photos.tar > undo.json  # real photos for the demo store (photos undo < undo.json)
#   run.sh admin create --phone 9876543210 --name "Asha"
#   run.sh admin setup-code --phone 9876543210   (new authenticator setup code)
#   run.sh admin key-fingerprint                 (check the escrow copy of the encryption key)
#   run.sh admin rotate-key [--dry-run]          (after setting a new ENCRYPTION_MASTER_KEY)
#   run.sh migrate up
#   run.sh offsite status                        (off-site backup copies)
set -euo pipefail
ROOT=/opt/siliconics
BACK="$ROOT/siliconia_backend"
ENVF="$BACK/deploy/compose/.env"
PROFILE=$(grep '^SILICONICS_PROFILE=' "$ENVF" | tail -1 | cut -d= -f2-); PROFILE=${PROFILE:-full}
cmd="${1:?usage: run.sh <demo|photos|admin|migrate|seed|offsite> [args...]}"; shift
if [ "$PROFILE" = lite ]; then
  export BACKEND_IMAGE="ghcr.io/raghavkhandelwal11/siliconia-backend:$(git -C "$BACK" rev-parse HEAD)"
  extra="$BACK/deploy/compose/docker-compose.lite.yml"
else
  extra="$BACK/deploy/compose/docker-compose.prod.yml"
fi
# -T when input or output is piped (backup.sh feeds dumps to offsite; a
# restore writes a dump to a file): a TTY would corrupt the bytes.
tty=(); { [ -t 0 ] && [ -t 1 ]; } || tty=(-T)
exec docker compose -f "$BACK/deploy/compose/docker-compose.yml" -f "$extra" --env-file "$ENVF" \
  run --rm --no-deps "${tty[@]}" api "/usr/local/bin/$cmd" "$@"
