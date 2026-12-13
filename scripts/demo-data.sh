#!/usr/bin/env bash
# Provision a rich, repeatable demo tenant: drivers with fresh positions, orders
# in every visible state, and a waiting order outside the matching radius.
# Requires curl + jq. Safe to run repeatedly: each run uses a new demo slug.
set -euo pipefail

cd "$(dirname "$0")/.."
mkdir -p .demo
rm -f .demo/admin-key
if [[ -f .env ]]; then
  set -a
  # shellcheck disable=SC1091
  source .env
  set +a
fi

API_URL="${API_URL:-http://localhost:${API_PORT:-8080}}"
DASHBOARD_URL="${DASHBOARD_URL:-http://localhost:${DASHBOARD_PORT:-3000}}"
BOOTSTRAP_TOKEN="${BOOTSTRAP_TOKEN:?BOOTSTRAP_TOKEN is required (see .env.example)}"
SUFFIX="$(date +%s)"
SLUG="harbor-demo-${SUFFIX}"
NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

command -v jq >/dev/null || { echo "jq is required" >&2; exit 1; }
api() { curl -fsS -H "Content-Type: application/json" "$@"; }

echo "==> waiting for $API_URL/readyz"
for _ in $(seq 1 30); do
  if curl -fsS "$API_URL/readyz" >/dev/null 2>&1; then break; fi
  sleep 1
done

echo "==> create demo tenant $SLUG"
TENANT_JSON="$(api -X POST "$API_URL/v1/tenants" \
  -H "X-Bootstrap-Token: $BOOTSTRAP_TOKEN" \
  -d "{\"slug\":\"$SLUG\",\"name\":\"Harbor Fleet Demo\",\"rate_limit_per_min\":1200}")"
TENANT_ID="$(jq -r .tenant.id <<<"$TENANT_JSON")"
ADMIN_KEY="$(jq -r .api_key <<<"$TENANT_JSON")"
DISPATCHER_KEY="$(api -X POST "$API_URL/v1/api-keys" -H "X-API-Key: $ADMIN_KEY" \
  -d '{"name":"demo dispatch desk","role":"dispatcher"}' | jq -r .api_key)"
VIEWER_KEY="$(api -X POST "$API_URL/v1/api-keys" -H "X-API-Key: $ADMIN_KEY" \
  -d '{"name":"demo read-only board","role":"viewer"}' | jq -r .api_key)"
umask 077
printf '%s' "$ADMIN_KEY" > .demo/admin-key

names=(
  "Ava Chen" "Ben Ortiz" "Carla Nunez" "Dev Patel" "Elena Rossi"
  "Femi Adeyemi" "Grace Kim" "Hugo Silva" "Iris Novak" "Jamal Carter"
)
vehicles=(sedan suv sedan van sedan suv sedan van sedan suv)
lats=(25.206400 25.208900 25.201900 25.210900 25.198900 25.213900 25.205400 25.217900 25.193900 25.221900)
lngs=(55.273331 55.275071 55.268743 55.279817 55.265579 55.270325 55.260833 55.282190 55.277444 55.262415)
driver_ids=()
driver_keys=()

echo "==> create ${#names[@]} drivers and ingest fresh positions"
for i in "${!names[@]}"; do
  phone="+1555$(printf '%07d%02d' "$((SUFFIX % 10000000))" "$i")"
  driver="$(api -X POST "$API_URL/v1/drivers" -H "X-API-Key: $ADMIN_KEY" \
    -d "{\"name\":\"${names[$i]}\",\"phone\":\"$phone\",\"vehicle_type\":\"${vehicles[$i]}\"}")"
  did="$(jq -r .driver.id <<<"$driver")"
  key="$(api -X POST "$API_URL/v1/api-keys" -H "X-API-Key: $ADMIN_KEY" \
    -d "{\"name\":\"${names[$i]} demo key\",\"role\":\"driver\",\"driver_id\":\"$did\"}" | jq -r .api_key)"
  api -X POST "$API_URL/v1/drivers/location" -H "X-API-Key: $key" \
    -d "{\"lat\":${lats[$i]},\"lng\":${lngs[$i]},\"heading\":90,\"speed\":8,\"timestamp\":\"$NOW\"}" >/dev/null
  driver_ids+=("$did")
  driver_keys+=("$key")
done

create_order() {
  local customer="$1" plat="$2" plng="$3" dlat="$4" dlng="$5" tag="$6"
  api -X POST "$API_URL/v1/orders" -H "X-API-Key: $DISPATCHER_KEY" \
    -H "Idempotency-Key: demo-$SUFFIX-$tag" \
    -d "{\"customer_name\":\"$customer\",\"pickup\":{\"lat\":$plat,\"lng\":$plng},\"dropoff\":{\"lat\":$dlat,\"lng\":$dlng}}"
}

transition() {
  local order_id="$1" state="$2"
  api -X POST "$API_URL/v1/orders/$order_id/transition" -H "X-API-Key: $DISPATCHER_KEY" \
    -d "{\"to\":\"$state\"}" >/dev/null
}

echo "==> create completed trips"
completed=0
for spec in \
  "Maya Patel|25.205100|55.271907|25.231900|55.271907" \
  "Jonas Reed|25.211900|55.279026|25.189900|55.262415" \
  "Sofia Alvarez|25.198900|55.266370|25.217900|55.282190"; do
  IFS='|' read -r name plat plng dlat dlng <<<"$spec"
  order="$(create_order "$name" "$plat" "$plng" "$dlat" "$dlng" "done-$completed")"
  oid="$(jq -r .order.id <<<"$order")"
  if [[ "$(jq -r .matched <<<"$order")" == "true" ]]; then
    transition "$oid" PICKED_UP
    transition "$oid" IN_TRANSIT
    transition "$oid" COMPLETED
    completed=$((completed + 1))
  fi
done

echo "==> create in-transit trips"
in_transit=0
for spec in \
  "Noah Williams|25.203900|55.271116|25.224900|55.285354" \
  "Priya Shah|25.209900|55.274280|25.197900|55.267952"; do
  IFS='|' read -r name plat plng dlat dlng <<<"$spec"
  order="$(create_order "$name" "$plat" "$plng" "$dlat" "$dlng" "transit-$in_transit")"
  oid="$(jq -r .order.id <<<"$order")"
  if [[ "$(jq -r .matched <<<"$order")" == "true" ]]; then
    transition "$oid" PICKED_UP
    transition "$oid" IN_TRANSIT
    in_transit=$((in_transit + 1))
  fi
done

echo "==> create picked-up and assigned trips"
order="$(create_order "Lena Fischer" 25.200900 55.275071 25.215900 55.280608 "picked")"
picked_oid="$(jq -r .order.id <<<"$order")"
[[ "$(jq -r .matched <<<"$order")" == "true" ]] && transition "$picked_oid" PICKED_UP

assigned=0
for spec in \
  "Oscar Diaz|25.207900|55.269534|25.219900|55.276653" \
  "Hana Sato|25.196900|55.271907|25.209900|55.261624"; do
  IFS='|' read -r name plat plng dlat dlng <<<"$spec"
  order="$(create_order "$name" "$plat" "$plng" "$dlat" "$dlng" "assigned-$assigned")"
  [[ "$(jq -r .matched <<<"$order")" == "true" ]] && assigned=$((assigned + 1))
done

echo "==> create a waiting order outside the matching radius"
waiting_order="$(create_order "Ruth Okafor" 25.234300 55.388026 25.240900 55.373155 "waiting")"
waiting_oid="$(jq -r .order.id <<<"$waiting_order")"
waiting_status="$(jq -r .order.status <<<"$waiting_order")"

echo "==> refresh driver heartbeats"
for i in "${!driver_ids[@]}"; do
  api -X POST "$API_URL/v1/drivers/location" -H "X-API-Key: ${driver_keys[$i]}" \
    -d "{\"lat\":${lats[$i]},\"lng\":${lngs[$i]},\"heading\":90,\"speed\":8,\"timestamp\":\"$NOW\"}" >/dev/null
done

cat <<EOF

Demo tenant is ready.

  Tenant:       $SLUG ($TENANT_ID)
  Dashboard:    $DASHBOARD_URL
  Admin key:    $ADMIN_KEY
  Dispatcher:   $DISPATCHER_KEY
  Viewer key:   $VIEWER_KEY

  Fleet:       10 drivers with fresh position pings
  Orders:      $completed completed, $in_transit in transit, 1 picked up, $assigned assigned
  Waiting:     1 order outside the matching radius ($waiting_oid, $waiting_status)

Open the dashboard, paste the admin key, and use the Dispatch board, Orders, Drivers,
and Usage views. Create a new dispatch from the dashboard to see live events arrive.
EOF
