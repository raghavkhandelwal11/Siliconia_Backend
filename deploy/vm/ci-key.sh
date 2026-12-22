#!/usr/bin/env bash
# Lets GitHub Actions deploy to a server, and nothing else (T10.4). Run it on
# YOUR computer, once per server; it needs `gh` signed in and your own SSH key:
#   bash deploy/vm/ci-key.sh production 161.118.171.9 ~/.ssh/siliconics_oracle
#   bash deploy/vm/ci-key.sh staging    <address>     ~/.ssh/siliconics_oracle
# It makes a new key pair, allows it on the server for the deploy command only,
# and stores the private half in the GitHub environment. The key is not shown
# and is removed from this computer. Run it again to replace the key.
set -euo pipefail
name="${1:?usage: ci-key.sh <staging|production> <server address> <your ssh key> [user]}"
host="${2:?server address}" own="${3:?your ssh key}" user="${4:-ubuntu}"
repo=raghavkhandelwal11/Siliconia_Backend
[ "$name" = staging ] || [ "$name" = production ] || { echo "staging or production" >&2; exit 2; }
dir=$(mktemp -d) && trap 'rm -rf "$dir"' EXIT
mark="siliconics-deploy-$name"
ssh-keygen -q -t ed25519 -N '' -C "$mark" -f "$dir/key"

echo "==> Allowing the key on $host (deploy only)"
line="restrict,command=\"bash /opt/siliconics/siliconia_backend/deploy/vm/ci-command.sh\" $(cat "$dir/key.pub")"
printf '%s\n' "$line" | ssh -i "$own" "$user@$host" \
  "umask 077; f=~/.ssh/authorized_keys; { grep -v ' $mark\$' \$f || true; cat; } > \$f.new && mv \$f.new \$f"
# Your own SSH already trusts this server, so take its key from there.
known=$(ssh-keygen -F "$host" | grep -v '^#') || { echo "Connect to $host once by hand first" >&2; exit 1; }

echo "==> Storing the secrets in the GitHub environment \"$name\""
gh api -X PUT "repos/$repo/environments/$name" >/dev/null
gh secret set VM_SSH_KEY -R "$repo" -e "$name" < "$dir/key"
printf '%s' "$known" | gh secret set VM_KNOWN_HOSTS -R "$repo" -e "$name"
printf '%s' "$host" | gh secret set VM_HOST -R "$repo" -e "$name"
printf '%s' "$user" | gh secret set VM_USER -R "$repo" -e "$name"
switch=$([ "$name" = staging ] && echo STAGING_ENABLED || echo DEPLOY_ENABLED)
echo "Done. Turn deploys on with: gh variable set $switch -b true -R $repo"
