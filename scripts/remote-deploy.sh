#!/usr/bin/env bash
# Runs deploy.sh for one version on a server, from GitHub Actions (T10.4).
# The server's key must match VM_KNOWN_HOSTS: nothing is trusted on first use.
set -euo pipefail
version="${1:?usage: remote-deploy.sh <version>}"
[[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]*$ ]] || { echo "Not a version: $version" >&2; exit 2; }
for v in VM_HOST VM_USER VM_SSH_KEY VM_KNOWN_HOSTS; do
  [ -n "${!v:-}" ] || { echo "::error::the secret $v is missing in this GitHub environment (deploy/vm/ci-key.sh)"; exit 1; }
done
dir=$(mktemp -d) && trap 'rm -rf "$dir"' EXIT
(umask 077 && printf '%s\n' "$VM_SSH_KEY" > "$dir/key" && printf '%s\n' "$VM_KNOWN_HOSTS" > "$dir/hosts")
# The key can only start a deploy: the server reads the version from the command.
ssh -i "$dir/key" -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$dir/hosts" \
  -o ServerAliveInterval=30 "$VM_USER@$VM_HOST" "deploy $version"
