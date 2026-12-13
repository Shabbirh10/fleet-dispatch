# PLAN — Multi-Tenant Real-Time Fleet & Dispatch Platform

> Working name: **Waypoint** — a multi-tenant fleet operations and dispatch API.
> Status: implementation plan. This document is written before application code and is the
> source of truth for layout, contracts, and verification.

---

## 1. Goals & Non-Goals

### Goals

1. **Strict tenant isolation** across PostgreSQL (RLS + tenant-scoped repositories) and Redis
   (tenant-prefixed keys). Tenant A must never observe or mutate Tenant B's drivers, orders,
   locations, or usage.
2. **Low-latency nearest-driver dispatch** using Redis Geo (`GEOADD`/`GEOSEARCH`), heartbeat
   sorted sets, and per-driver distributed locks (`SET NX PX`) so concurrent orders can never
   double-book a driver. PostgreSQL is the durable system of record; Redis is a rebuildable index.
3. **Correct order lifecycle** enforced by a single, tested state machine with optimistic
   compare-and-set in SQL and an append-only audit trail.
4. **Real-time streaming** of driver locations and order state changes over WebSockets,
   fanned out across API replicas via Redis Pub/Sub, with tenant filtering at the hub.
5. **Operational readiness**: per-tenant rate limiting, usage metering/billing summary,
   Prometheus metrics, structured `slog` JSON logs with `request_id`/`tenant_id`,
   liveness/readiness probes, graceful shutdown.
6. **Reproducible delivery**: docker-compose stack, multi-stage API image, CI with race tests +
   lint + image build + Terraform validation, and Terraform for AWS (VPC, ECS Fargate, RDS
   PostgreSQL/PostGIS, ElastiCache Redis, ALB, Secrets Manager, CloudWatch).
7. **Minimal live dashboard** (Next.js App Router + TS + Tailwind) that authenticates with an
   API key and shows orders, drivers, usage, and a live WebSocket feed.

### Non-Goals (documented trade-offs)

- No billing/payment integration; usage is metered and priced from configuration for estimates.
- No full geocoding/routing provider; ETA uses a deterministic haversine + road-factor model.
- No mobile driver app; a driver simulator script exercises the location API.
- Single-region deployment (Terraform is parameterized but not multi-region).
- Dashboard is an operator console, not a production-grade customer portal.

---

## 2. Monorepo Layout

```
fleet-dispatch/
├── PLAN.md / README.md / .env.example / Makefile / docker-compose.yml
├── services/api/                      # Go 1.23+ module (API + dispatch engine + worker)
│   ├── cmd/
│   │   ├── api/main.go                # HTTP API, WS, optional in-process worker
│   │   ├── worker/main.go             # stream consumer + stale-driver eviction
│   │   ├── migrate/main.go            # migration runner
│   │   └── seed/main.go               # dev seed: tenant, keys, drivers, orders
│   ├── internal/
│   │   ├── config/                    # typed env config (no hardcoded secrets)
│   │   ├── core/                      # domain types, state machine, ETA/surge, ports
│   │   ├── auth/                      # API-key hashing, HS256 JWT, gin middleware, RBAC
│   │   ├── store/postgres/            # pgxpool repository, tenant-scoped tx + RLS
│   │   ├── store/migrations/          # embedded SQL migrations + runner
│   │   ├── geo/                       # Redis Geo index + heartbeat zset
│   │   ├── lock/                      # Redis SET NX PX locks
│   │   ├── broker/                    # Redis Pub/Sub (live) + Streams (async tasks)
│   │   ├── meter/                     # Redis usage counters
│   │   ├── dispatch/                  # matching engine (lock + CAS + ETA/surge)
│   │   ├── service/                   # fleet, tenant/key, usage application services
│   │   ├── httpapi/                   # gin router, handlers, middleware, error mapping
│   │   ├── wshub/                     # WebSocket hub: rooms, fanout, backpressure
│   │   ├── worker/                    # eviction, stream consumer, retry matcher
│   │   ├── metrics/                   # Prometheus registry & middleware
│   │   └── fakes/                     # in-memory test doubles implementing core ports
│   ├── migrations/                    # (optional symlink) — embedded under internal/store
│   ├── Dockerfile
│   └── go.mod / go.sum
├── apps/dashboard/                    # Next.js App Router + TypeScript + Tailwind
├── infra/terraform/                   # AWS: network, ECS, RDS, ElastiCache, ALB, alarms
├── .github/workflows/ci.yml
└── scripts/                           # dev bootstrap + driver simulator
```

Binaries: `api`, `worker`, `migrate`, `seed` from one module. Single deployable image can run
either binary (`command: ["/app/api"]`), which keeps versions in lockstep.

---

## 3. Domain Model & Database Schema

All tables that belong to a tenant carry `tenant_id UUID NOT NULL`. Every tenant-owned query
goes through a repository helper that opens a transaction and runs
`SELECT set_config('app.tenant_id', $1, true)`, so **RLS is always active** even if a future
handler forgets a `WHERE tenant_id = ...`.

### 3.1 Tables

| Table | Purpose | Key constraints |
|---|---|---|
| `tenants` | Fleet operator / organization | `slug` unique, plan, per-minute rate limit, status |
| `drivers` | Driver roster + last known fix | `(tenant_id, phone)` unique, `status ∈ {available,busy,offline}`, GiST on `last_location` |
| `api_keys` | Hashed scoped credentials | `key_hash` unique, `role ∈ {admin,dispatcher,driver,viewer}`, optional `driver_id` |
| `orders` | Dispatch/ride records | status check, PostGIS pickup/dropoff, optional `idempotency_key` unique per tenant |
| `order_events` | Append-only state audit | `seq` monotonic, from/to status, actor, metadata |
| `driver_location_history` | Route history / replay | indexed `(tenant_id, driver_id, ping_ts DESC)` |
| `usage_daily` | Flushed usage aggregates | PK `(tenant_id, day, metric)` |
| `webhook_endpoints` | Outbound notification targets | per-tenant URL + hashed signing secret |
| `notification_log` | Delivery audit/outbox | status, attempts, last error |

### 3.2 Row-Level Security

RLS is enabled **and forced** on `tenants`, `drivers`, `api_keys`, `orders`, `order_events`,
`driver_location_history`, `usage_daily`, `webhook_endpoints`, `notification_log`:

```sql
CREATE POLICY orders_tenant_select ON orders FOR SELECT
  USING (tenant_id = nullif(current_setting('app.tenant_id', true), '')::uuid);
-- INSERT/UPDATE/DELETE similarly; tenants gets INSERT WITH CHECK (true)
-- because tenant provisioning is a platform operation with no tenant context.
```

Authentication is a special case: the API-key lookup ignores tenant context. It is exposed to the
application as a `SECURITY DEFINER` function `lookup_api_key(bytea)` with a pinned
`search_path`, returning only the fields needed to establish identity. It cannot be used to read
arbitrary rows. The application role is **not** a superuser and does not own the tables in
production (migrations run as a separate role).

### 3.3 Redis Key Space (all tenant-prefixed)

```
t:{tenant}:geo:drivers                 ZSET via GEOADD — driver_id -> [lng, lat]
t:{tenant}:hb:drivers                  ZSET — driver_id -> last_ping_unix_ms
t:{tenant}:driver:{id}:state          HASH — available, lat, lng, heading, speed, ping_ts
t:{tenant}:lock:driver:{id}           STRING — SET NX PX 8000
t:{tenant}:rl:{minute}                STRING — INCR, EXPIRE 90
t:{tenant}:usage:{YYYY-MM-DD}         HASH — metric -> counter
t:{tenant}:live                       PUB/SUB channel — WS fanout
t:{tenant}:stream:events              STREAM — async tasks/notifications
tenants:active                        SET — tenants with presence (worker scan)
```

TTL policy: heartbeat entries older than `DRIVER_STALE_AFTER` are evicted by the worker; the
Geo entry is removed and the driver marked offline. Geo/Redis is rebuildable from the last fix in
PostgreSQL. Locks expire in 8 s (max critical section is a few ms) so a crashed API instance
cannot permanently block a driver.

---

## 4. Geospatial Dispatch & Order Lifecycle

### 4.1 State Machine

```
CREATED ──► SEARCHING ──► ASSIGNED ──► PICKED_UP ──► IN_TRANSIT ──► COMPLETED
   │            │            │             │              │
   └──► CANCELLED ◄──────────┴─────────────┘        (IN_TRANSIT is terminal except COMPLETED)
```

Rules (single source of truth in `internal/core/order.go`):

| From | Allowed to |
|---|---|
| `CREATED` | `SEARCHING`, `CANCELLED` |
| `SEARCHING` | `ASSIGNED`, `CANCELLED` |
| `ASSIGNED` | `PICKED_UP`, `CANCELLED` |
| `PICKED_UP` | `IN_TRANSIT`, `CANCELLED` |
| `IN_TRANSIT` | `COMPLETED` |
| `COMPLETED`, `CANCELLED` | — (terminal) |

Every transition is `UPDATE ... WHERE tenant_id=$1 AND id=$2 AND status=$expected` inside a
transaction with an `order_events` insert. Zero rows updated ⇒ `409 Conflict`. Cancelling an
assigned order releases the driver (status `available`, heartbeat retained). Completing an order
does the same.

### 4.2 Matching Flow (`POST /v1/orders`)

1. Validate tenant, RBAC (`dispatcher`/`admin`), payload, coordinates, idempotency key.
2. Insert order in `CREATED` (PostGIS point), transition to `SEARCHING`.
3. `GEOSEARCH` pickup radius (default 5 000 m, max 25 candidates) sorted by distance.
4. Filter candidates: heartbeat fresher than `DRIVER_STALE_AFTER` **and** `available == true`.
5. For each candidate in distance order:
   a. `SET t:{t}:lock:driver:{id} NX PX 8000`. Losers try the next driver.
   b. Atomic DB claim: `UPDATE drivers SET status='busy' WHERE id=$ AND status='available'`.
   c. Atomic order assignment: `UPDATE orders SET status='ASSIGNED', assigned_driver_id=...,
      eta_seconds=..., surge_multiplier=... WHERE id=$ AND status='SEARCHING'`.
   d. On either failure, release driver claim and try next. On success, commit, append audit,
      publish `order.assigned`, unlock.
6. No candidate ⇒ order stays `SEARCHING`; response `202` with `matched=false`. A background
   retry matcher (worker) re-attempts with exponential backoff up to `MAX_DISPATCH_ATTEMPTS`.
7. Compute deterministic fare estimate, ETA, and surge from demand/supply in the pickup radius.

**Correctness argument (double-booking):** the distributed lock serializes concurrent dispatchers
on a driver. Inside the critical section the DB claim is a second, authoritative guard
(`UPDATE ... WHERE status='available'`). Even if a lock expires mid-flight, at most one order can
win the claim. The reverse (order assigned twice) is prevented by the `status='SEARCHING'` CAS.
The race test exercises this with N goroutines, M < N drivers, and asserts every driver is
assigned at most once.

### 4.3 Location Ingestion & Staleness

`POST /v1/drivers/location` (role `driver` for its own `driver_id`, or `dispatcher`/`admin`):

- Reject `timestamp` older than `MAX_PING_AGE` (default 120 s) or >30 s in the future (`422`).
- Reject driver not in tenant (`404`) — checked in Redis **and** PostgreSQL, tenant-scoped.
- Pipeline: `GEOADD`, `HSET` state (available=1), `ZADD` heartbeat, history row insert,
  usage `location_pings_count`, publish `driver.location` to Pub/Sub.
- The worker periodically evicts heartbeat entries older than the stale threshold, removes the
  geo member, marks the driver `offline`, and publishes `driver.offline`.

### 4.4 ETA & Surge (deterministic)

- `road_distance = haversine * 1.35` (road factor), minimum 50 m.
- Speed: driver-reported speed clamped to `[4, 22] m/s`, else 9 m/s.
- `eta = ceil(road_distance / speed) + 30 s` pickup overhead.
- Demand = nearby orders in `CREATED`/`SEARCHING` (excluding this one) + 1; supply = fresh
  available drivers nearby, floor 1.
- `surge = clamp(round2(1 + 0.25 * (demand/supply - 1)), 1.00, 3.00)`, 1.00 if demand ≤ supply.
- Fare estimate = base + per-km × dropoff distance + per-minute × ETA, multiplied by surge.
  All rates come from config, so tests fix the clock/math.

### 4.5 Real-Time Flow

```
Driver app ──POST /v1/drivers/location──► API ──GEOADD/HSET/ZADD──► Redis
                                            │
                                            ├──PUBLISH t:{t}:live──► all API replicas
                                            │                           │
Dispatcher ◄──── WS /v1/ws/track ◄──────────┴────► WS hub (per-tenant rooms)
                                            └──XADD t:{t}:stream:events──► worker
                                                                            ├─ notification/webhook
                                                                            ├─ usage flush
                                                                            └─ retry matching
```

WebSocket messages: `hello`, `driver.location`, `driver.offline`, `order.updated`,
`order.assigned`, server `ping` every 25 s. Query params: `token` (API key or JWT, since browser
WS cannot set arbitrary headers), optional `order_id`, optional `bbox`. The hub verifies the
tenant from the token and **only** subscribes to that tenant's channel. Slow consumers (buffer
64) are disconnected rather than blocking the hub. `active_ws_connections` is a Prometheus gauge.

---

## 5. API Contract (v1)

| Method | Path | Role | Notes |
|---|---|---|---|
| `POST` | `/v1/tenants` | platform bootstrap key (`BOOTSTRAP_TOKEN`) | Create tenant; demo convenience, disabled if token unset |
| `POST` | `/v1/api-keys` | `admin` | Issue scoped key; plaintext returned exactly once |
| `GET` | `/v1/api-keys` | `admin` | List key metadata (never the secret) |
| `DELETE` | `/v1/api-keys/:id` | `admin` | Revoke |
| `POST` | `/v1/drivers` | `admin`, `dispatcher` | Create driver |
| `GET` | `/v1/drivers` | any authenticated role | List, filter `status` |
| `POST` | `/v1/drivers/location` | `driver` (self), `dispatcher`, `admin` | GPS ping |
| `POST` | `/v1/orders` | `admin`, `dispatcher` | Create + match (idempotent) |
| `GET` | `/v1/orders` | any authenticated | List, filter status |
| `GET` | `/v1/orders/:id` | any authenticated; driver only if assigned | Detail + events + route |
| `POST` | `/v1/orders/:id/transition` | `admin`, `dispatcher`; driver only `PICKED_UP`/`IN_TRANSIT`/`COMPLETED` for own order | CAS state change |
| `GET` | `/v1/usage` | `admin`, `viewer` | Metering + estimated bill |
| `POST` | `/v1/webhooks` | `admin` | Register notification target |
| `GET` | `/v1/ws/track` | any authenticated | Live stream |
| `GET` | `/healthz` | public | Liveness (process only) |
| `GET` | `/readyz` | public | Postgres + Redis + schema check |
| `GET` | `/metrics` | public (network-restricted in prod) | Prometheus |

Auth: `X-API-Key: fdk_...` or `Authorization: Bearer <api-key-or-jwt>`. JWT HS256 claims:
`sub` (key/user id), `tid`, `role`, `driver_id`, `exp`, `iat`, `jti`.
Errors are RFC7807-style JSON: `{ "error": { "code", "message", "request_id" } }`.

---

## 6. Observability

- **Metrics** (`/metrics`, custom registry):
  `http_requests_total{route,method,status}`, `http_request_duration_seconds`,
  `dispatch_latency_seconds`, `dispatch_attempts_total{result}`,
  `geo_match_requests_total{result}`, `geo_match_candidates`,
  `active_ws_connections` (gauge), `order_state_transitions_total{from,to}`,
  `rate_limit_rejections_total`, `usage_events_total{metric}`,
  `stale_driver_evictions_total`, `worker_stream_events_total{result}`,
  `db_pool_*`, build info.
- **Logs**: `slog` JSON to stdout. Base fields: `service`, `version`, `env`, `request_id`,
  `tenant_id`, `role`, `method`, `path`, `status`, `latency_ms`. Location pings log at debug
  level to avoid volume; order lifecycle at info; errors at error with `err`.
- **Tracing-ready**: request ID propagated via `X-Request-ID`; all service calls accept
  `context.Context` so OpenTelemetry can be added without refactoring.
- **Health**: `/healthz` returns 200 unless shutting down; `/readyz` pings PG (`SELECT 1`) and
  Redis (`PING`) with a 1 s timeout and checks migrations table; 503 with component details
  otherwise.
- **Alerts (Terraform)**: ALB 5xx rate, p99 latency, ECS CPU/memory, RDS connections/storage,
  Redis CPU/evictions, zero healthy targets.

---

## 7. CI/CD & Infrastructure

### CI (`.github/workflows/ci.yml`)

1. **Go**: `gofmt -l` check, `go vet ./...`, `golangci-lint run` (config in repo),
   `go test -race -coverprofile=coverage.out ./...`, upload coverage artifact.
2. **Build**: `go build ./...`; Docker Buildx build of `services/api/Dockerfile` with cache
   (no push on PR).
3. **Terraform**: `terraform fmt -check -recursive`, `terraform init -backend=false`,
   `terraform validate`, `tflint` (AWS ruleset) in `infra/terraform`.
4. **Dashboard**: `npm ci`, `npm run lint`, `npm run build` with `NEXT_PUBLIC_API_URL` stub.
5. **Compose smoke** (optional job on main): start PG/Redis, run migrations, hit `/readyz`.

Pinned tool versions via `actions/setup-go`, `hashicorp/setup-terraform`, `golangci-lint-action`.

### Terraform (AWS, `infra/terraform/`)

- VPC: 3 AZs, public ALB subnets + private app/data subnets, NAT, flow logs.
- ECR repository + ECS Fargate cluster/service (API & worker), ALB with health checks,
  autoscaling on CPU/request count.
- RDS PostgreSQL 16 with `postgis` extension (parameter group, encrypted, Multi-AZ,
  automated backups, deletion protection, Secrets Manager-managed password).
- ElastiCache Redis 7 (TLS, auth token in Secrets Manager, automatic failover).
- Security groups: ALB→API, API→RDS/Redis, no public DB/Redis.
- IAM least-privilege execution/task roles; CloudWatch log groups; alarms + SNS.
- Secrets injected via `secrets` from Secrets Manager — **no secrets in variables or state**.
- Separate S3/DynamoDB backend example (commented/partial config) and `terraform.tfvars.example`.
- Outputs: ALB DNS, cluster/service names, RDS endpoint (sensitive), Redis endpoint (sensitive).

---

## 8. Configuration (typed env)

Key variables (see `.env.example`): `APP_ENV`, `HTTP_ADDR`, `DATABASE_URL`, `DB_MAX_CONNS`,
`REDIS_ADDR`, `REDIS_PASSWORD`, `REDIS_TLS`, `JWT_SECRET`, `BOOTSTRAP_TOKEN`, `AUTO_MIGRATE`,
`DISPATCH_RADIUS_M`, `DISPATCH_MAX_CANDIDATES`, `DRIVER_STALE_AFTER`, `MAX_PING_AGE`,
`LOCK_TTL`, `DEFAULT_RATE_LIMIT`, `PLAN_BASE_FARE_CENTS`, `PLAN_PER_KM_CENTS`,
`PLAN_PER_MIN_CENTS`, `WORKER_ENABLED`, `LOG_LEVEL`, `CORS_ORIGINS`.

Rules: no secret defaults; startup fails fast if `DATABASE_URL`, `REDIS_ADDR`, or `JWT_SECRET`
is missing outside `APP_ENV=test`. `BOOTSTRAP_TOKEN` empty disables tenant self-service.

---

## 9. Testing Strategy

- **Unit/domain**: state machine full matrix, invalid transitions, terminal states, ETA/surge
  determinism.
- **Dispatch**: concurrent race (e.g. 24 orders / 5 drivers) asserting no driver assigned twice
  and no order assigned twice; stale heartbeat filtering; radius sorting; no-candidate path;
  lock failure fallback; idempotency.
- **Auth/RBAC**: key hash verification, revoked/expired keys, role gates per route, driver
  self-scoping, tenant mismatch → 404 (never 403 leaks existence).
- **HTTP**: full flow with fakes (tenant → key → driver → ping → order → transition → usage),
  rate limit 429, validation errors, readiness failure.
- **WS**: two tenants connected; event published for A is never delivered to B; order filter.
- **Integration** (opt-in `-tags=integration`): real Postgres/Redis via compose for migrations,
  RLS smoke test (`SET ROLE`/tenant setting), GEOSEARCH behavior.
- All fakes are in `internal/fakes` and implement the same ports as Redis/Postgres adapters.

Commands:

```bash
cd services/api
go test -v -race ./...
go vet ./...
gofmt -l .
go test -race -cover ./...
# integration (requires docker compose up postgres redis)
go test -tags=integration -race ./internal/store/postgres
```

---

## 10. Delivery Order

1. PLAN.md (this file), `.env.example`, repo scaffolding.
2. Domain (`core`), ports, state machine, ETA/surge + unit tests.
3. Postgres schema/RLS + repository, Redis geo/lock/broker/meter adapters.
4. Dispatch engine + fakes + concurrency tests.
5. Auth, services, HTTP API, WS hub, middleware/metrics + handler tests.
6. Worker + migrations + seed + docker-compose + Dockerfile.
7. Dashboard, Terraform, CI, README.
8. Run `go test -v -race ./...`, `go vet ./...`, build, compose validation, fix everything.
