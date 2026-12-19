#!/usr/bin/env bash
set -euo pipefail

if [ ! -f .env ]; then
  echo "Missing .env. Run 'make init' first." >&2
  exit 1
fi

# shellcheck disable=SC1091
set -a
source .env
set +a

BASE_URL="${ALURJET_DEMO_BASE_URL:-http://127.0.0.1:8080}"
MOCK_URL="${ALURJET_DEMO_MOCK_URL:-http://127.0.0.1:8081}"
ADMIN_KEY="${ALURJET_ADMIN_API_KEY:?ALURJET_ADMIN_API_KEY is required in .env}"
WEBHOOK_TOKEN="$(printf '%s' "${ALURJET_WEBHOOK_TOKENS_JSON:?ALURJET_WEBHOOK_TOKENS_JSON is required in .env}" | sed -n 's/.*"order-to-api"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"

if [ -z "$WEBHOOK_TOKEN" ]; then
  echo "Failed to extract order-to-api token from ALURJET_WEBHOOK_TOKENS_JSON" >&2
  exit 1
fi

echo "==> 1. Checking API healthz..."
curl --fail -sS "${BASE_URL}/healthz"
echo ""

echo "==> 2. Importing flow order-to-api (create or update)..."
create_status="$(curl -sS -o /tmp/alurjet_demo_flow.json -w '%{http_code}' \
  -X POST "${BASE_URL}/api/v1/flows" \
  -H "Authorization: Bearer ${ADMIN_KEY}" \
  -H 'Content-Type: application/yaml' \
  --data-binary @docs/examples/order-to-api.yaml)"
if [ "$create_status" = "409" ]; then
  curl --fail -sS -X PUT "${BASE_URL}/api/v1/flows/order-to-api" \
    -H "Authorization: Bearer ${ADMIN_KEY}" \
    -H 'Content-Type: application/yaml' \
    --data-binary @docs/examples/order-to-api.yaml
  echo ""
elif [ "$create_status" = "201" ]; then
  cat /tmp/alurjet_demo_flow.json
  echo ""
else
  echo "Unexpected flow import status: ${create_status}" >&2
  cat /tmp/alurjet_demo_flow.json >&2
  exit 1
fi
rm -f /tmp/alurjet_demo_flow.json

event_id="demo-order-$(date +%s)"
echo "==> 3. Sending webhook (${event_id})..."
ingest_resp="$(curl --fail -sS -X POST "${BASE_URL}/api/v1/webhooks/order-to-api" \
  -H "X-Webhook-Token: ${WEBHOOK_TOKEN}" \
  -H "X-Event-ID: ${event_id}" \
  -H 'Content-Type: application/json' \
  --data-binary @docs/examples/order-event.json)"
echo "$ingest_resp"

exec_id="$(printf '%s' "$ingest_resp" | sed -n 's/.*"execution_id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
if [ -z "$exec_id" ]; then
  echo "Failed to parse execution_id from ingest response" >&2
  exit 1
fi

echo "==> 4. Waiting for worker to deliver execution ${exec_id}..."
for _ in $(seq 1 15); do
  detail="$(curl --fail -sS -H "Authorization: Bearer ${ADMIN_KEY}" "${BASE_URL}/api/v1/executions/${exec_id}")"
  if printf '%s' "$detail" | grep -q '"status":"succeeded"'; then
    echo "$detail"
    echo "==> 5. Latest mock receiver deliveries:"
    curl --fail -sS "${MOCK_URL}/_received"
    echo ""
    echo "Demo succeeded."
    exit 0
  fi
  sleep 1
done

echo "Timed out waiting for execution ${exec_id} to succeed." >&2
exit 1
