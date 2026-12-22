#!/usr/bin/env bash
# Deploys a version on the VM (default: main) and rolls back if the new version is not healthy
# within 3 minutes: the schema back to the version it had (the new release's
# Down migrations), then the previous code. Run by the deploy workflow over
# SSH, or by hand. Changes to this file take effect from the NEXT deploy: the
# copy on the server runs first and only then updates the code.
#   deploy.sh              the newest main
#   deploy.sh v1.4.0       a release tag or a commit that is on main; an older
#                          one goes back to it (the schema stays: migrations
#                          are expand-only, so older code runs on it)
#   SILICONICS_PROFILE=full  (Ampere VM): builds both repos on the server.
#   SILICONICS_PROFILE=lite  (1 GB VM):   pulls the backend image built by the
#                            images workflow; the web app is on Netlify.
set -euo pipefail
ROOT=/opt/siliconics
BACK="$ROOT/siliconia_backend" FRONT="$ROOT/siliconia_frontend"
ENVF="$BACK/deploy/compose/.env"
val() { grep "^$1=" "$ENVF" | tail -1 | cut -d= -f2-; }
PROFILE=$(val SILICONICS_PROFILE); PROFILE=${PROFILE:-full}
DOMAIN=$(val SITE_ADDRESS)
FILES=(-f "$BACK/deploy/compose/docker-compose.yml" -f "$BACK/deploy/compose/docker-compose.$([ "$PROFILE" = lite ] && echo lite || echo prod).yml")
COMPOSE=(docker compose "${FILES[@]}" --env-file "$ENVF")
IMAGE_REPO=ghcr.io/raghavkhandelwal11/siliconia-backend

healthy() {
  for _ in $(seq 1 36); do
    curl -fsS "https://$DOMAIN/api/v1/readyz" >/dev/null 2>&1 && return 0
    sleep 5
  done
  return 1
}

# Servers set up before T7.6 have no app role yet: give the API and worker
# their own non-owner database login (migrate sets its password).
if ! grep -q '^APP_DATABASE_URL=.' "$ENVF"; then
  sed -i '/^APP_DATABASE_URL=/d' "$ENVF"
  db=$(val DATABASE_URL); db=${db#*@}
  echo "APP_DATABASE_URL=postgres://siliconia_app:$(openssl rand -hex 16)@$db" >> "$ENVF"
  echo "==> Added APP_DATABASE_URL (API and worker no longer connect as the table owner)"
fi

prev_back=$(git -C "$BACK" rev-parse HEAD)
prev_front=""
[ "$PROFILE" = full ] && prev_front=$(git -C "$FRONT" rev-parse HEAD)

REF="${1:-origin/main}"
[[ "$REF" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]*$ ]] || { echo "Not a version: $REF" >&2; exit 2; }
echo "==> Updating to $REF ($PROFILE)"
git -C "$BACK" fetch -q --tags origin main
target=$(git -C "$BACK" rev-parse --verify -q "$REF^{commit}") || { echo "Unknown version: $REF" >&2; exit 2; }
git -C "$BACK" merge-base --is-ancestor "$target" origin/main || { echo "$REF is not on main, so it has not passed the checks" >&2; exit 2; }
git -C "$BACK" checkout -q --detach "$target"
[ "$PROFILE" = full ] && git -C "$FRONT" fetch -q origin main && git -C "$FRONT" checkout -q --detach origin/main

up() { # $1 = backend commit to run
  if [ "$PROFILE" = lite ]; then
    export BACKEND_IMAGE="$IMAGE_REPO:$1"
    "${COMPOSE[@]}" pull -q && "${COMPOSE[@]}" up -d --no-build --remove-orphans
  else
    APP_VERSION="${1:0:7}" "${COMPOSE[@]}" up -d --build --remove-orphans
  fi
}

# Schema version before this release migrates (T8.5): a failed release is
# rolled back to it. Same rule as goose: the newest row per version decides.
schema_version() {
  "${COMPOSE[@]}" exec -T postgres psql -U "$(val POSTGRES_USER)" -d "$(val POSTGRES_DB)" -Atc \
    "SELECT coalesce(max(version_id), 0) FROM (SELECT DISTINCT ON (version_id) version_id, is_applied
       FROM goose_db_version ORDER BY version_id, id DESC) v WHERE is_applied" 2>/dev/null
}
prev_schema=$(schema_version || true)

new_back=$(git -C "$BACK" rev-parse HEAD)
echo "    backend ${new_back:0:7} (schema now ${prev_schema:-unknown})"
if up "$new_back" && healthy; then
  echo "==> Healthy"
  docker image prune -f >/dev/null
  exit 0
fi

echo "!!> Not healthy: rolling back to backend ${prev_back:0:7}"
# Undo this release's migrations with ITS image (the old one does not know
# them), while nothing is writing, before the old code starts.
now_schema=$(schema_version || true)
if [ -n "$prev_schema" ] && [ -n "$now_schema" ] && [ "$now_schema" -gt "$prev_schema" ]; then
  echo "    schema $now_schema -> $prev_schema"
  "${COMPOSE[@]}" stop api worker >/dev/null 2>&1 || true
  if ! "${COMPOSE[@]}" run --rm --no-deps -e MIGRATE_ALLOW_DOWN=rollback migrate /usr/local/bin/migrate down-to "$prev_schema"; then
    echo "!!> Schema rollback failed; starting the old code on the newer schema (migrations are expand-only, so it should run)"
  fi
fi
git -C "$BACK" checkout -q --detach "$prev_back"
[ -n "$prev_front" ] && git -C "$FRONT" checkout -q --detach "$prev_front"
up "$prev_back" || true
healthy && echo "==> Rolled back" || echo "!!> Rollback is not healthy either: check '${COMPOSE[*]} logs'"
exit 1
