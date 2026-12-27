#!/usr/bin/env bash
# Run a command with a Postgres for the store tests: the one in STACKIT_TEST_DATABASE_URL, a
# throwaway one from the Postgres that is installed here, or the container that the tests start
# themselves. Fails if there is none, because the tests would skip themselves.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: bash scripts/with-postgres.sh <command> [args...]" >&2
  exit 2
fi

if [ -n "${STACKIT_TEST_DATABASE_URL:-}" ]; then
  exec "$@"
fi

# Debian keeps these out of the PATH.
for bin in /usr/lib/postgresql/*/bin; do
  if [ -x "$bin/initdb" ]; then
    PATH="$bin:$PATH"
  fi
done

if ! command -v initdb >/dev/null 2>&1; then
  if docker info >/dev/null 2>&1; then
    exec "$@"
  fi
  echo "no Postgres for the store tests: run it with scripts/with-tools.sh, start Docker, or set STACKIT_TEST_DATABASE_URL" >&2
  exit 1
fi

# A short path, because the name of a socket has a limit of about 100 characters.
dir="$(mktemp -d /tmp/stackit-pg.XXXXXX)"
as=()
if [ "$(id -u)" = 0 ]; then
  # Postgres refuses to run as root.
  as=(runuser -u postgres -- env "PATH=$PATH")
  chown postgres "$dir"
fi
trap '${as[@]+"${as[@]}"} pg_ctl -D "$dir/data" -m immediate stop >/dev/null 2>&1 || true; rm -rf "$dir"' EXIT

${as[@]+"${as[@]}"} initdb -D "$dir/data" -U stackit -A trust --no-sync >"$dir/log" 2>&1 || {
  cat "$dir/log" >&2
  exit 1
}
# Only a socket in that directory, so several of these can run at the same time.
${as[@]+"${as[@]}"} pg_ctl -D "$dir/data" -w -l "$dir/server.log" -o "-c listen_addresses='' -k $dir -F" start >/dev/null || {
  cat "$dir/log" "$dir/server.log" >&2
  exit 1
}
createdb -h "$dir" -U stackit stackit_test

STACKIT_TEST_DATABASE_URL="postgres://stackit@/stackit_test?host=$dir&sslmode=disable" "$@"
