# Waypoint — Multi-Tenant Real-Time Fleet & Dispatch

Waypoint is a production-shaped fleet operations platform: drivers stream GPS, dispatchers create
orders, and the API matches the nearest available driver in real time. Every tenant is isolated in
PostgreSQL (row-level security) and Redis (tenant-prefixed keys), while live updates fan out to
operator dashboards over WebSockets backed by Redis Pub/Sub.

- **Go API** (`gin`, `pgx/v5`, `go-redis`) with an atomic dispatch engine
- **PostgreSQL 16 + PostGIS** as the durable system of record
- **Redis 7** for Geo matching, distributed locks, rate limits, metering, Pub/Sub, and Streams
- **Next.js 16** operator console with a live map, order ledger, driver roster, and usage view
- **Terraform** for AWS (VPC, ECS Fargate, RDS, ElastiCache, ALB, Secrets Manager, alarms)
- **CI** with race tests, integration tests against real PostGIS/Redis, image builds, and
  Terraform validation

The architecture, contracts, and correctness arguments are documented in [`PLAN.md`](PLAN.md).

## See it first

- **[Open the public read-only demo](apps/dashboard/app/demo/page.tsx)** — illustrative Dubai operations board; no API
  key or backend setup required. The basemap is provided by OpenStreetMap.
- **[Read the engineering case study](apps/dashboard/app/case-study/page.tsx)** — assignment safety, tenant isolation, and
  dependency failure behavior, with links to the code and CI evidence below.
- **Run the interactive demo locally:** `make up && make demo`, then connect with the Admin key
  printed by the script at `http://localhost:3000`.

The public demo uses sample data and does not connect to a shared production API. For the real
dispatch workflow, run the local stack and create an order from the authenticated board.

## At a glance

| | |
|---|---|
| **Architecture** | Go API + PostgreSQL/PostGIS + Redis + Next.js dashboard + AWS Terraform |
| **Correctness** | Per-driver Redis lock, transactional Postgres driver claim, order status compare-and-set |
| **Isolation** | Forced Postgres RLS, tenant-scoped repository transactions, tenant-prefixed Redis keys and live channels |
| **Verification** | [CI workflow](.github/workflows/ci.yml) runs Go race/coverage and PostGIS/Redis integration jobs, dashboard checks, container builds, and Terraform validation |
| **Known limits** | ETA is a deterministic distance model; no external routing/geocoding provider, mobile driver app, or published load benchmark |

---

## Architecture

```
                 ┌─────────────────────────────┐
  Driver app ───►│  POST /v1/drivers/location  │
                 └──────────────┬──────────────┘
                                │ GEOADD / HSET / ZADD / XADD
                                ▼
  ┌──────────────┐        ┌───────────┐         ┌──────────────────┐
  │  Next.js     │◄──WS───│  Go API   │◄───────►│  PostgreSQL 16   │
  │  dashboard   │        │  (gin)    │  pgx    │  + PostGIS, RLS  │
  └──────────────┘        └─────┬─────┘         └──────────────────┘
                                │
                          ┌─────▼─────┐
                          │  Redis 7  │  geo index · locks · rate limits
                          │           │  Pub/Sub · Streams · meters
                          └─────┬─────┘
                                │ stream consumer
                          ┌─────▼─────┐
                          │  Worker   │  stale eviction · retry matching
                          │           │  usage flush · webhooks
                          └───────────┘
```

**Dispatch in one paragraph.** An order is inserted as `CREATED`, moved to `SEARCHING`, and matched
against `GEOSEARCH` candidates in the pickup radius. Candidates are filtered by heartbeat freshness
and availability, then claimed in distance order with a per-driver Redis lock (`SET NX PX`) and an
authoritative Postgres CAS (`status = 'available'`). The order itself is assigned with
`WHERE status = 'SEARCHING'`, so neither a driver nor an order can be double-booked even if a lock
expires. If nobody is available the order stays `SEARCHING` and the worker retries with backoff.

---

## Repository layout

```
fleet-dispatch/
├── PLAN.md                       # design, contracts, correctness notes
├── docker-compose.yml            # Postgres/PostGIS, Redis, API, worker, dashboard, Prometheus, Grafana
├── .env.example                  # every runtime setting, no real secrets
├── Makefile                      # local + CI helper targets
├── scripts/smoke.sh              # end-to-end curl walkthrough
├── scripts/demo-data.sh          # rich tenant, fleet, and every order state
├── services/api/
│   ├── cmd/{api,worker,migrate,seed}
│   └── internal/
│       ├── core/                 # domain types, state machine, ETA/surge, ports
│       ├── dispatch/             # nearest-driver matching engine + race tests
│       ├── store/postgres/       # tenant-scoped repository, RLS, integration tests
│       ├── store/migrations/     # embedded SQL schema + runner
│       ├── geo/ lock/ broker/ meter/ ratelimit/
│       ├── auth/ service/ httpapi/ wshub/ worker/
│       └── fakes/                # in-memory ports for fast HTTP/dispatch tests
├── apps/dashboard/               # Next.js App Router operator console
├── infra/terraform/              # AWS stack (no secrets in variables or state)
└── .github/workflows/ci.yml
```

---

## Quick start

Requirements: Docker (with Compose), plus `jq` for the smoke script.

```bash
cp .env.example .env          # replace JWT_SECRET and BOOTSTRAP_TOKEN outside local dev
make up                       # builds and starts the full stack
make seed                     # creates a demo tenant and prints API keys as JSON
```

`make seed` is safe to re-run: it reports that the demo tenant already exists instead of failing.
Use `make clean && make up && make seed` when you want freshly generated demo credentials.

For a fuller visual demo, run:

```bash
make demo                     # 10 drivers, 9 orders across every state, fresh pings
```

It prints an admin key plus dispatcher/viewer keys. Paste the admin key into the dashboard to see
the map, order board, driver roster, live feed, and usage meters populated.

Services:

| Service | URL | Notes |
|---|---|---|
| API | http://localhost:8080 | `/healthz`, `/readyz`, `/metrics` |
| Dashboard | http://localhost:3000 | paste the admin API key from `make seed` or `make demo` |
| Prometheus | http://localhost:9090 | scrapes the API |
| Grafana | http://localhost:3001 | `admin` / `admin` by default |

If a port is already taken, override it in `.env` (`API_PORT`, `POSTGRES_PORT`, `REDIS_PORT`,
`DASHBOARD_PORT`, `PROMETHEUS_PORT`, `GRAFANA_PORT`), set `NEXT_PUBLIC_API_URL` to the
dashboard-visible API URL, and add the dashboard origin to `CORS_ORIGINS` (the WebSocket
upgrader uses the same allowlist). The datastore ports are only for host-run tooling; Compose
services still talk over the internal network.

Run the end-to-end smoke test against the live stack:

```bash
make smoke
```

It creates a tenant with the bootstrap token, creates a driver and scoped driver key, ingests a
GPS ping, creates an order (nearest-driver match), advances the state machine to `COMPLETED`,
and prints the usage summary.

### Local development without Compose

```bash
docker compose up -d postgres redis
make migrate                     # or run services/api/cmd/migrate
cd services/api && go run ./cmd/seed
cd services/api && go run ./cmd/api
# in another shell
cd apps/dashboard && npm ci && npm run dev
```

`AUTO_MIGRATE=true` also runs migrations at API startup; concurrent instances are safe because the
runner takes a Postgres advisory lock.

---

## Authentication and RBAC

Send either `X-API-Key: fdk_...` or `Authorization: Bearer <api-key-or-jwt>`.

| Role | Capabilities |
|---|---|
| `admin` | everything, including API keys, webhooks, usage |
| `dispatcher` | drivers, orders, transitions, live stream |
| `driver` | own GPS pings; advance only its assigned order |
| `viewer` | read-only orders/drivers/usage/live stream |

API keys are 192-bit random secrets stored as SHA-256 digests; the plaintext is shown once.
`GET /v1/me` returns the caller's tenant, role, and capabilities for UI gating.

Tenant provisioning uses the platform bootstrap token, not a tenant key:

```bash
curl -sS -X POST http://localhost:8080/v1/tenants \
  -H "Content-Type: application/json" \
  -H "X-Bootstrap-Token: $BOOTSTRAP_TOKEN" \
  -d '{"slug":"acme-fleet","name":"Acme Fleet","rate_limit_per_min":600}' | jq
```

The response contains `tenant.id` and a one-time `api_key` with the `admin` role.

---

## API examples

Set the key from `make seed`, `make demo`, or a tenant provisioning response:

```bash
export API=http://localhost:8080
export KEY=fdk_replace_me
```

Create a driver:

```bash
curl -sS -X POST "$API/v1/drivers" \
  -H "X-API-Key: $KEY" -H "Content-Type: application/json" \
  -d '{"name":"Ava Chen","phone":"+14155550101","vehicle_type":"sedan"}' | jq
```

Create a driver-scoped key:

```bash
DRIVER_ID=...
curl -sS -X POST "$API/v1/api-keys" \
  -H "X-API-Key: $KEY" -H "Content-Type: application/json" \
  -d "{\"name\":\"Ava driver\",\"role\":\"driver\",\"driver_id\":\"$DRIVER_ID\"}" | jq
```

Ingest a GPS ping (driver key; dispatcher/admin may pass `driver_id`):

```bash
curl -sS -X POST "$API/v1/drivers/location" \
  -H "X-API-Key: $DRIVER_KEY" -H "Content-Type: application/json" \
  -d "{\"lat\":37.7750,\"lng\":-122.4185,\"heading\":90,\"speed\":9,\"timestamp\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}" | jq
```

Create an order. `Idempotency-Key` makes retries safe:

```bash
curl -sS -X POST "$API/v1/orders" \
  -H "X-API-Key: $KEY" -H "Content-Type: application/json" \
  -H "Idempotency-Key: order-1001" \
  -d '{
        "customer_name":"Ada Lovelace",
        "pickup":{"lat":37.7752,"lng":-122.4180},
        "dropoff":{"lat":37.8020,"lng":-122.4180}
      }' | jq
```

`matched: true` returns `201` with the assigned driver, ETA, surge multiplier, and fare estimate.
No available driver returns `202` with the order in `SEARCHING`.

Advance the order (the assigned driver key, dispatcher, or admin):

```bash
curl -sS -X POST "$API/v1/orders/$ORDER_ID/transition" \
  -H "X-API-Key: $DRIVER_KEY" -H "Content-Type: application/json" \
  -d '{"to":"PICKED_UP"}' | jq
# then IN_TRANSIT, then COMPLETED
```

Order detail includes the append-only event audit and the recorded route:

```bash
curl -sS "$API/v1/orders/$ORDER_ID" -H "X-API-Key: $KEY" | jq '{status:.order.status, events:(.events|length), route:(.route|length)}'
curl -sS "$API/v1/usage" -H "X-API-Key: $KEY" | jq
```

### WebSocket tracking

Browsers cannot set arbitrary headers on `WebSocket`, so the token is a query parameter. An
optional `order_id` filters the stream to one order; the server always scopes to the token's
tenant.

```bash
npx wscat -c "ws://localhost:8080/v1/ws/track?token=$KEY"
# or
npx wscat -c "ws://localhost:8080/v1/ws/track?token=$KEY&order_id=$ORDER_ID"
```

Messages are JSON: `hello`, `driver.location`, `driver.offline`, `order.updated`,
`order.assigned`, plus periodic server pings. Slow consumers are disconnected rather than allowed
to block the hub.

---

## Configuration

All settings are typed and validated at startup; see `.env.example`. Important ones:

| Variable | Default | Purpose |
|---|---|---|
| `DATABASE_URL` | — | Postgres DSN. Alternatively `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_SSL_MODE` |
| `DB_MAX_CONNS` | `20` | pgx pool size |
| `REDIS_ADDR` | — | `host:port`; `REDIS_PASSWORD` falls back to `REDIS_AUTH_TOKEN` |
| `REDIS_TLS` | `false` | enable for ElastiCache |
| `JWT_SECRET` | — | HS256 signing key (≥32 bytes outside development/test) |
| `BOOTSTRAP_TOKEN` | empty | empty disables `POST /v1/tenants` |
| `AUTO_MIGRATE` | `false` | migrate at API startup |
| `DISPATCH_RADIUS_M` | `5000` | nearest-driver search radius |
| `DISPATCH_MAX_CANDIDATES` | `25` | GEOSEARCH result cap |
| `MAX_DISPATCH_ATTEMPTS` | `10` | worker retry budget |
| `DRIVER_STALE_AFTER` | `90s` | heartbeat freshness threshold |
| `MAX_PING_AGE` / `MAX_CLOCK_SKEW` | `120s` / `30s` | GPS timestamp validation |
| `LOCK_TTL` | `8s` | per-driver Redis lock TTL |
| `DEFAULT_RATE_LIMIT` | `600` | per-tenant requests/minute |
| `PLAN_*_CENTS` | see example | fare and usage estimates |
| `CORS_ORIGINS` | `http://localhost:3000` | browser origins allowed |
| `WORKER_ENABLED` | `false` | run the worker inside the API process |

---

## Observability

- **Structured logs**: `slog` JSON to stdout with `request_id`, `tenant_id`, `role`, route,
  status, and latency. `X-Request-ID` is honored and echoed.
- **Metrics**: `/metrics` exposes HTTP histograms/counters, dispatch latency and outcomes,
  geo match results, active WebSockets, state transitions, rate-limit rejections, usage events,
  stale evictions, stream consumer results, and Go runtime/DB pool metrics.
- **Health**: `/healthz` is process liveness; `/readyz` checks Postgres, Redis, and migrations.
- **Dashboards/alerts**: Compose provisions Prometheus + Grafana. Terraform creates CloudWatch
  alarms (ALB 5xx, p99 latency, unhealthy targets, ECS CPU/memory, RDS CPU/connections/storage,
  Redis CPU/evictions) with an SNS topic.

---

## Testing

```bash
cd services/api
gofmt -l .
go vet ./...
go test -v -race ./...

# Real PostGIS + Redis adapters (opt-in)
docker compose up -d postgres redis
TEST_DATABASE_URL='postgres://waypoint:waypoint-dev-password@localhost:5432/waypoint?sslmode=disable' \
TEST_REDIS_ADDR=localhost:6379 \
go test -tags=integration -race -v ./internal/store/postgres
```

Adjust the port in `TEST_DATABASE_URL` if `POSTGRES_PORT` is overridden. The integration suite
creates a temporary non-superuser role and `SET ROLE`s it, so `FORCE ROW LEVEL SECURITY` is
actually exercised instead of being bypassed by the Compose superuser.

What is covered:

- order state-machine matrix and terminal states
- deterministic ETA, surge, and fare calculations
- concurrent dispatch race with more orders than drivers: zero double-assignment
- stale heartbeat and future-clock ping filtering
- tenant isolation and RBAC across HTTP, with tenant mismatch returning 404
- idempotent order creation and rate limiting
- WebSocket tenant isolation and per-order filtering
- Postgres RLS and SECURITY DEFINER credential lookup
- Redis Geo ordering, stale eviction, lock semantics, and Pub/Sub isolation

Dashboard checks:

```bash
cd apps/dashboard
npm ci
npm run lint
npx tsc --noEmit
npm run build
```

---

## Terraform (AWS)

The stack is under `infra/terraform`: a 3-AZ VPC, public ALB subnets, private app/data subnets,
NAT gateways, ECS Fargate API/worker/migrate task definitions, an ALB with WebSocket-friendly
idle timeout and stickiness, Multi-AZ RDS PostgreSQL 16 with PostGIS, ElastiCache Redis with
TLS + AUTH, Secrets Manager, ECR, CloudWatch logs/alarms/dashboard, and S3 access logs.

Secrets are generated with `random_password` and stored in Secrets Manager. They are **not**
passed as Terraform variables and are **not** emitted as outputs. Use encrypted remote state:

```bash
cd infra/terraform
cp backend.tf.example backend.tf          # S3 + DynamoDB (or Terraform Cloud)
cp terraform.tfvars.example terraform.tfvars
terraform init
terraform plan -out tfplan
terraform apply tfplan
```

> Terraform state still contains the generated secret values from `random_password`; that is why
> remote state must be encrypted and access-controlled. Rotate secrets by tainting/replacing the
> `random_password` resources and rolling the services.

Build and push the API image, then deploy:

```bash
REGION=us-east-1
REPO="$(terraform output -raw ecr_repository_url)"
aws ecr get-login-password --region "$REGION" | docker login --username AWS --password-stdin "${REPO%%/*}"
docker buildx build --platform linux/amd64 -t "$REPO:latest" services/api --push
# The API service tracks var.image_tag (default "latest"); force a new deployment if needed:
aws ecs update-service --cluster "$(terraform output -raw ecs_cluster_name)" \
  --service "$(terraform output -raw api_service_name)" --force-new-deployment
aws ecs update-service --cluster "$(terraform output -raw ecs_cluster_name)" \
  --service "$(terraform output -raw worker_service_name)" --force-new-deployment
```

The API task definition sets `AUTO_MIGRATE=true`, so the first task creates the schema (the
migration runner uses an advisory lock). For controlled rollouts, run the dedicated migrate task
definition before deploying:

```bash
NETWORK="$(terraform output -json migrate_task_network)"
aws ecs run-task \
  --cluster "$(terraform output -raw ecs_cluster_name)" \
  --task-definition "$(terraform output -raw migrate_task_definition_arn)" \
  --launch-type FARGATE \
  --network-configuration "awsvpcConfiguration={subnets=[$(jq -r '.subnets|join(",")' <<<"$NETWORK")],securityGroups=[$(jq -r '.security_groups|join(",")' <<<"$NETWORK")],assignPublicIp=DISABLED}"
```

Retrieve the generated credentials for smoke tests:

```bash
aws secretsmanager get-secret-value \
  --secret-id "$(terraform output -raw app_secret_arn)" \
  --query SecretString --output text | jq
# {"JWT_SECRET":"...","BOOTSTRAP_TOKEN":"..."}

aws secretsmanager get-secret-value \
  --secret-id "$(terraform output -raw redis_auth_secret_arn)" \
  --query SecretString --output text
```

The RDS master password is managed by RDS (`rds_master_secret_arn`) and never appears in task
definitions. API and worker task definitions reference the application and Redis secrets by ARN.

Build the dashboard with the API URL from Terraform:

```bash
docker buildx build --platform linux/amd64 \
  --build-arg NEXT_PUBLIC_API_URL="$(terraform output -raw dashboard_build_arg)" \
  -t <your-dashboard-repo>:latest apps/dashboard --push
```

Set `certificate_arn` for HTTPS (HTTP redirects automatically) and `dashboard_origin` to the
dashboard's public origin so CORS and WebSocket origins are accepted. Key operational variables
include `alarm_email`, `api_min_count`/`api_max_count`, `single_nat_gateway`, and
`secret_recovery_window_days`.

Local Terraform checks (no local install required):

```bash
make tf-fmt
make tf-lint
make tf-validate
```

---

## CI/CD

`.github/workflows/ci.yml` runs on pushes to `main` and pull requests:

1. **Go** — formatting check, `go vet`, `golangci-lint`, race tests with coverage, and integration
   tests against real `postgis/postgis` and Redis service containers.
2. **Dashboard** — `npm ci`, lint, typecheck, production build.
3. **Containers** — builds the API and dashboard images and validates `docker compose config`.
4. **Terraform** — `fmt -check`, `init -backend=false`, `validate`, and `tflint`.

Toolchain versions are pinned in the workflow and `services/api/go.mod`.

---

## Design trade-offs

- **Redis is an index, not the source of truth.** Locations, orders, events, and usage live in
  Postgres. Redis can be rebuilt from the last fixes and active orders; a Redis restart degrades
  matching temporarily but loses no durable state.
- **Two guards, not one.** Locks reduce contention; the Postgres CAS is what makes double-booking
  impossible. The lock can expire mid-flight without violating correctness.
- **At-least-once worker.** Streams give at-least-once delivery; handlers are idempotent by order
  state/idempotency key, and retries stop at `MAX_DISPATCH_ATTEMPTS`.
- **SHA-256 for API keys.** Keys are 192-bit random values, so a fast hash is appropriate.
  User-chosen passwords would require bcrypt/argon2; there are none in this system.
- **Deterministic ETA/surge.** No external routing provider: haversine × 1.35 road factor, clamped
  speed, and a demand/supply ratio clamped to `[1.00, 3.00]`. This is explainable and testable,
  not a promise of real-world arrival accuracy.
- **Usage is metering, not invoicing.** Daily aggregates and a Redis live view produce estimates;
  no payment integration or tax handling.
- **Single region.** Terraform is parameterized but does not attempt active-active multi-region.
- **Operator dashboard, not a customer portal.** Auth is API-key based and stored client-side for
  the demo; a production SaaS would add SSO and per-user sessions.
- **RLS needs a non-superuser role.** `FORCE ROW LEVEL SECURITY` does not constrain superusers.
  Compose's bootstrap superuser is convenient for development; production must run the app as a
  non-owner role with only the required grants (the integration test demonstrates this setup).
  Grant table, sequence, and function access explicitly—missing sequence grants fail at the first
  `INSERT` even when RLS is configured correctly:

  ```sql
  GRANT USAGE ON SCHEMA public TO waypoint_app;
  GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO waypoint_app;
  GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO waypoint_app;
  GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA public TO waypoint_app;
  ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO waypoint_app;
  ALTER DEFAULT PRIVILEGES IN SCHEMA public
    GRANT USAGE, SELECT ON SEQUENCES TO waypoint_app;
  ```

## Known limitations

- No driver mobile app or push notifications; the location endpoint is the integration point.
- No geocoding, turn-by-turn routing, or traffic data.
- Webhook delivery uses HMAC signatures and retries but has no dead-letter queue UI.
- The dashboard requires a manual API key paste; there is no login screen.
- Terraform provisions ECR and ECS but not a dashboard hosting layer (build the image and host it
  on your platform of choice, pointing `NEXT_PUBLIC_API_URL` at the ALB).
