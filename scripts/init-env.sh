#!/usr/bin/env bash
set -euo pipefail

if [ -f .env ]; then
  echo ".env already exists. Remove or back it up before running make init." >&2
  exit 1
fi

rand_hex() {
  local bytes="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes"
  else
    od -An -N"$bytes" -tx1 /dev/urandom | tr -d ' \n'
  fi
}

db_pass="$(rand_hex 16)"
root_pass="$(rand_hex 16)"
admin_key="$(rand_hex 24)"
webhook_token="$(rand_hex 24)"
target_token="$(rand_hex 24)"

sed \
  -e "s|replace-with-local-db-password|${db_pass}|g" \
  -e "s|replace-with-separate-local-root-password|${root_pass}|g" \
  -e "s|replace-with-long-random-admin-token|${admin_key}|g" \
  -e "s|replace-with-long-random-webhook-token|${webhook_token}|g" \
  -e "s|replace-with-target-api-token|${target_token}|g" \
  .env.example > .env

chmod 600 .env 2>/dev/null || true
echo "Created .env with random local secrets (not printed)."
