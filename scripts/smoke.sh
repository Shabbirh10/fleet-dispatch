#!/usr/bin/env bash
# End-to-end smoke test: provisions a tenant, driver, location ping, order and
# full lifecycle, then prints the usage summary. Requires curl + jq.
set -euo pipefail

cd "$(dirname "$0")/.."
if [[ -f .env ]]; then
  set -a
  # shellcheck disable=SC1091
  source .env
  set +a
fi

API_URL="${API_URL:-http://localhost:${API_PORT:-8080}}"
BOOTSTRAP_TOKEN="${BOOTSTRAP_TOKEN:?BOOTSTRAP_TOKEN is required (see .env.example)}"
SUFFIX="$(date +%s)"
SLUG="smoke-${SUFFIX}"
COORDS_PICKUP='{"lat":37.7752,"lng":-122.4180}'
COORDS_DROPOFF='{"lat":37.8020,"lng":-122.4180}'

command -v jq >/dev/null || { echo "jq is required" >&2; exit 1; }
api() { curl -fsS -H "Content-Type: application/json" "$@"; }

echo "==> waiting for $API_URL/readyz"
for _ in $(seq 1 30); do
  if curl -fsS "$API_URL/readyz" >/dev/null 2>&1; then break; fi
  sleep 1
done

echo "==> create tenant $SLUG"
TENANT_JSON="$(api -X POST "$API_URL/v1/tenants" \
  -H "X-Bootstrap-Token: $BOOTSTRAP_TOKEN" \
  -d "{\"slug\":\"$SLUG\",\"name\":\"Smoke Fleet\",\"rate_limit_per_min\":600}")"
TENANT_ID="$(jq -r .tenant.id <<<"$TENANT_JSON")"
ADMIN_KEY="$(jq -r .api_key <<<"$TENANT_JSON")"
echo "    tenant: $TENANT_ID"

echo "==> create driver + scoped driver key"
DRIVER_JSON="$(api -X POST "$API_URL/v1/drivers" -H "X-API-Key: $ADMIN_KEY" \
  -d "{\"name\":\"Smoke Driver\",\"phone\":\"+1555$SUFFIX\",\"vehicle_type\":\"sedan\"}")"
DRIVER_ID="$(jq -r .driver.id <<<"$DRIVER_JSON")"
DRIVER_KEY_JSON="$(api -X POST "$API_URL/v1/api-keys" -H "X-API-Key: $ADMIN_KEY" \
  -d "{\"name\":\"smoke driver\",\"role\":\"driver\",\"driver_id\":\"$DRIVER_ID\"}")"
DRIVER_KEY="$(jq -r .api_key <<<"$DRIVER_KEY_JSON")"

echo "==> ingest GPS ping"
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
api -X POST "$API_URL/v1/drivers/location" -H "X-API-Key: $DRIVER_KEY" \
  -d "{\"lat\":37.7750,\"lng\":-122.4185,\"heading\":90,\"speed\":9,\"timestamp\":\"$NOW\"}" \
  | jq '{accepted, status: .driver.status}'

echo "==> create order (nearest-driver matching)"
ORDER_JSON="$(api -X POST "$API_URL/v1/orders" -H "X-API-Key: $ADMIN_KEY" \
  -H "Idempotency-Key: smoke-$SUFFIX" \
  -d "{\"customer_name\":\"Smoke Customer\",\"pickup\":$COORDS_PICKUP,\"dropoff\":$COORDS_DROPOFF}")"
ORDER_ID="$(jq -r .order.id <<<"$ORDER_JSON")"
jq '{matched, status: .order.status, driver: .order.assigned_driver_id, eta_seconds: .order.eta_seconds, surge: .order.surge_multiplier, fare_cents: .order.fare_cents}' <<<"$ORDER_JSON"

echo "==> drive the state machine"
for STATE in PICKED_UP IN_TRANSIT COMPLETED; do
  api -X POST "$API_URL/v1/orders/$ORDER_ID/transition" -H "X-API-Key: $DRIVER_KEY" \
    -d "{\"to\":\"$STATE\"}" | jq -r '.order.status'
done

echo "==> order detail"
api "$API_URL/v1/orders/$ORDER_ID" -H "X-API-Key: $DRIVER_KEY" \
  | jq '{status: .order.status, events: (.events|length), route_points: (.route|length)}'

echo "==> usage"
api "$API_URL/v1/usage" -H "X-API-Key: $ADMIN_KEY" | jq '{day, metrics, active_drivers, estimated_cents}'

echo
echo "Smoke test passed. API key for the dashboard:"
echo "  export WAYPOINT_API_KEY=$ADMIN_KEY"
