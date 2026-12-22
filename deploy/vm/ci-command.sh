#!/usr/bin/env bash
# The only command the GitHub deploy key can run on the server (T10.4;
# installed by ci-key.sh). It accepts "deploy <version>" and nothing else.
set -euo pipefail
if [[ "${SSH_ORIGINAL_COMMAND:-}" =~ ^deploy\ ([A-Za-z0-9][A-Za-z0-9._/-]*)$ ]]; then
  exec bash /opt/siliconics/siliconia_backend/deploy/vm/deploy.sh "${BASH_REMATCH[1]}"
fi
echo "This key can only deploy: deploy <version>" >&2
exit 2
