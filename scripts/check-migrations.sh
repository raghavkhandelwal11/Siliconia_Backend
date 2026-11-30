#!/usr/bin/env bash
# Fails when a new or changed migration does something an automatic rollback
# cannot survive: the previous code version still expects the old schema.
#   Unsafe in one release: DROP COLUMN, DROP TABLE, RENAME COLUMN/TABLE,
#   changing a column's type, SET NOT NULL on an existing column.
#   Safe way: expand, then contract. Add the new column or table first and
#   ship code that uses both; remove the old one in a LATER release.
# A deliberate exception: put this line in the migration with the reason,
#   -- migration-safety: reviewed <why it is safe>
# Usage: scripts/check-migrations.sh <base git ref>   (default origin/main)
set -euo pipefail
base="${1:-origin/main}"
pattern='drop[[:space:]]+column|drop[[:space:]]+table|rename[[:space:]]+(column|to)|alter[[:space:]]+column[[:space:]]+[a-z0-9_"]+[[:space:]]+(set[[:space:]]+data[[:space:]]+)?type|set[[:space:]]+not[[:space:]]+null'
files=$(git diff --name-only --diff-filter=AM "$base"...HEAD -- 'db/migrations/*.sql' || true)
[ -z "$files" ] && { echo "migration check: no new or changed migrations"; exit 0; }
bad=0
for f in $files; do
  grep -q -- '-- migration-safety: reviewed' "$f" && { echo "migration check: $f marked reviewed"; continue; }
  # Only the Up part runs on deploy; the Down part is meant to undo things.
  up=$(sed -n '/-- +goose Up/,/-- +goose Down/p' "$f" | grep -v '^[[:space:]]*--')
  if hits=$(printf '%s\n' "$up" | grep -inE "$pattern"); then
    echo "::error file=$f::This migration breaks rollback: $(echo "$hits" | head -3 | tr '\n' ' ')"
    echo "  Expand first, contract in a later release, or add '-- migration-safety: reviewed <reason>'."
    bad=1
  fi
done
[ "$bad" = 0 ] && echo "migration check: $(echo "$files" | wc -l | tr -d ' ') migration(s) safe for rollback"
exit "$bad"
