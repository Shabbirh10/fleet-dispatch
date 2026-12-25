# Waypoint

Fleet dispatch backend with an operator dashboard. Drivers send GPS pings, dispatchers create orders, and the API assigns the nearest available driver. Each tenant is isolated in Postgres with row-level security, and live updates reach the dashboard over WebSockets.

![Waypoint demo board](docs/screenshots/dispatch-demo.png)

## How it works

- Go API (gin, pgx, go-redis) with a worker for stale-driver eviction, retry matching and usage rollups.
- PostgreSQL 16 with PostGIS stores tenants, drivers, orders and the append-only event log.
- Redis 7 handles geo lookups, per-driver locks, rate limits, Pub/Sub for live updates and the dispatch stream.
- Next.js 16 dashboard with a live map, order board, driver roster and usage meters.
- Dispatch is safe under concurrency: a Redis lock plus a conditional Postgres update means a driver or an order can't be double-booked even if the lock expires.

## Run it

You need Docker with Compose and `jq`.

```bash
cp .env.example .env
make up          # builds and starts the whole stack
make seed        # creates a demo tenant and prints API keys
```

Open http://localhost:3000 and paste the admin key printed by `make seed`. For a fuller demo with 10 drivers and orders in every state:

```bash
make demo
```

| Service | URL |
| --- | --- |
| API | http://localhost:8080 |
| Dashboard | http://localhost:3000 |
| Prometheus | http://localhost:9090 |
| Grafana | http://localhost:3001 (`admin` / `admin`) |

You don't need the backend running to look around. The dashboard includes a static public demo at `/demo` and a case study walkthrough at `/case-study`.

## Tests

```bash
make test                 # go test -race ./...
make test-integration     # needs Postgres and Redis running (make up)
make smoke                # curl walkthrough against the running stack
make dashboard-check      # lint, typecheck and build the dashboard
```

## Auth and API keys

Send `X-API-Key: fdk_...` or `Authorization: Bearer <api-key-or-jwt>`. Roles are `admin`, `dispatcher`, `driver` and `viewer`; `GET /v1/me` returns the caller's tenant and capabilities. Tenant provisioning uses the bootstrap token:

```bash
curl -sS -X POST http://localhost:8080/v1/tenants \
  -H "Content-Type: application/json" \
  -H "X-Bootstrap-Token: $BOOTSTRAP_TOKEN" \
  -d '{"slug":"acme-fleet","name":"Acme Fleet","rate_limit_per_min":600}'
```

## Deployment

`infra/terraform` contains the AWS stack: VPC, ECS Fargate, RDS PostgreSQL with PostGIS, ElastiCache Redis, ALB, Secrets Manager and CloudWatch alarms. CI in `.github/workflows/ci.yml` runs the race tests, PostGIS/Redis integration tests, dashboard checks and Terraform validation.

Known limits: ETA is a deterministic distance estimate (no routing or geocoding provider), there is no driver mobile app (the location endpoint is the integration point), and there is no login screen; you paste an API key.
