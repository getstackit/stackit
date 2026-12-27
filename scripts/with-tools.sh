#!/usr/bin/env bash
# Run a command with some of the tools in mise.toml, which mise installs first if they are missing:
#   bash scripts/with-tools.sh node,pnpm pnpm --version
# The checks in trib.yaml use it, so that any machine with mise can run them without spending
# minutes on the rest of mise.toml, which is for people. Without mise, the tools have to be there.
set -euo pipefail

if [ "$#" -lt 2 ]; then
  echo "usage: bash scripts/with-tools.sh <tool,...> <command> [args...]" >&2
  exit 2
fi
tools="$1"
shift

if ! command -v mise >/dev/null 2>&1; then
  exec "$@"
fi
# Whoever runs this file already trusts the repository.
export MISE_TRUSTED_CONFIG_PATHS="$PWD${MISE_TRUSTED_CONFIG_PATHS:+:$MISE_TRUSTED_CONFIG_PATHS}"
MISE_ENABLE_TOOLS="$tools" exec mise exec -- "$@"
