# Waypoint

**Live Demo:** [waypoint-dispatch-ten.vercel.app/demo](https://waypoint-dispatch-ten.vercel.app/demo) · **Case Study:** [/case-study](https://waypoint-dispatch-ten.vercel.app/case-study) · **API:** [waypoint-api-62sl.onrender.com/healthz](https://waypoint-api-62sl.onrender.com/healthz) *(free tier — API wakes in ~50s after idle)*

Fleet dispatch API and operator dashboard. Drivers send GPS pings, dispatchers create orders, and the API assigns the nearest available driver. Tenants are isolated with Postgres row-level security, and live updates go over WebSockets.

![Waypoint demo board](docs/screenshots/dispatch-demo.png)
![Waypoint case study](docs/screenshots/case-study.png)

Go API + worker, PostgreSQL/PostGIS, Redis, and a Next.js dashboard. Terraform for AWS lives in `infra/terraform`.

## Run it

Needs Docker and `jq`.

```bash
cp .env.example .env
make up
make seed      # prints the demo API keys
```

Open http://localhost:3000 and paste the admin key. `make demo` seeds 10 drivers and orders in every state. There's also a static demo at `/demo` on the dashboard if you just want to look around.

Tests: `make test` (unit/race), `make test-integration` (needs Postgres and Redis up), `make smoke` (curl walkthrough).

Auth uses `X-API-Key` or a Bearer token, with `admin`, `dispatcher`, `driver` and `viewer` roles.
