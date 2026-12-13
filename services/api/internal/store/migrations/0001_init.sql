-- Waypoint initial schema.
-- Every tenant-owned table is protected by FORCE ROW LEVEL SECURITY, keyed on
-- app.tenant_id, which the repository sets per transaction. Tenant provisioning
-- and credential lookup use narrowly scoped SECURITY DEFINER functions.

CREATE EXTENSION IF NOT EXISTS postgis;

CREATE TABLE IF NOT EXISTS schema_migrations (
    version    text PRIMARY KEY,
    applied_at timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Tenants
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS tenants (
    id                 uuid PRIMARY KEY,
    slug               text NOT NULL UNIQUE,
    name               text NOT NULL,
    plan               text NOT NULL DEFAULT 'standard',
    rate_limit_per_min integer NOT NULL DEFAULT 600 CHECK (rate_limit_per_min > 0),
    status             text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended')),
    created_at         timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Drivers
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS drivers (
    id             uuid PRIMARY KEY,
    tenant_id      uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name           text NOT NULL,
    phone          text NOT NULL,
    vehicle_type   text NOT NULL DEFAULT 'sedan',
    status         text NOT NULL DEFAULT 'offline'
                   CHECK (status IN ('available', 'busy', 'offline')),
    last_lat       double precision,
    last_lng       double precision,
    last_heading   double precision,
    last_speed_mps double precision,
    last_location  geography(Point, 4326),
    last_ping_at   timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, phone),
    UNIQUE (tenant_id, id)
);

CREATE INDEX IF NOT EXISTS drivers_tenant_status_idx ON drivers (tenant_id, status);
CREATE INDEX IF NOT EXISTS drivers_location_gix ON drivers USING GIST (last_location);

-- ---------------------------------------------------------------------------
-- API keys (hashed; plaintext is shown once at creation)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS api_keys (
    id           uuid PRIMARY KEY,
    tenant_id    uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    name         text NOT NULL,
    key_prefix   text NOT NULL,
    key_hash     bytea NOT NULL UNIQUE,
    role         text NOT NULL CHECK (role IN ('admin', 'dispatcher', 'driver', 'viewer')),
    driver_id    uuid,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz,
    CONSTRAINT api_keys_driver_tenant_fk
        FOREIGN KEY (tenant_id, driver_id) REFERENCES drivers (tenant_id, id) ON DELETE SET NULL,
    CONSTRAINT api_keys_driver_role_chk
        CHECK (role <> 'driver' OR driver_id IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS api_keys_tenant_idx ON api_keys (tenant_id);

-- ---------------------------------------------------------------------------
-- Orders
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS orders (
    id                  uuid PRIMARY KEY,
    tenant_id           uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    external_ref        text NOT NULL DEFAULT '',
    customer_name       text NOT NULL,
    customer_phone      text NOT NULL DEFAULT '',
    status              text NOT NULL DEFAULT 'CREATED'
                        CHECK (status IN ('CREATED', 'SEARCHING', 'ASSIGNED', 'PICKED_UP', 'IN_TRANSIT', 'COMPLETED', 'CANCELLED')),
    pickup_lat          double precision NOT NULL,
    pickup_lng          double precision NOT NULL,
    dropoff_lat         double precision NOT NULL,
    dropoff_lng         double precision NOT NULL,
    pickup              geography(Point, 4326) NOT NULL,
    dropoff             geography(Point, 4326) NOT NULL,
    pickup_address      text NOT NULL DEFAULT '',
    dropoff_address     text NOT NULL DEFAULT '',
    distance_meters     integer NOT NULL DEFAULT 0,
    eta_seconds         integer NOT NULL DEFAULT 0,
    surge_multiplier    numeric(4, 2) NOT NULL DEFAULT 1.00,
    fare_cents          bigint NOT NULL DEFAULT 0,
    assigned_driver_id  uuid,
    idempotency_key     text NOT NULL DEFAULT '',
    dispatch_attempts   integer NOT NULL DEFAULT 0,
    version             integer NOT NULL DEFAULT 0,
    cancel_reason       text NOT NULL DEFAULT '',
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    assigned_at         timestamptz,
    picked_up_at        timestamptz,
    completed_at        timestamptz,
    cancelled_at        timestamptz,
    CONSTRAINT orders_driver_tenant_fk
        FOREIGN KEY (tenant_id, assigned_driver_id) REFERENCES drivers (tenant_id, id) ON DELETE SET NULL,
    UNIQUE (tenant_id, id)
);

CREATE UNIQUE INDEX IF NOT EXISTS orders_idempotency_uidx
    ON orders (tenant_id, idempotency_key) WHERE idempotency_key <> '';
CREATE INDEX IF NOT EXISTS orders_tenant_created_idx ON orders (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS orders_tenant_status_idx ON orders (tenant_id, status);
CREATE INDEX IF NOT EXISTS orders_searching_idx ON orders (tenant_id) WHERE status = 'SEARCHING';
CREATE INDEX IF NOT EXISTS orders_pickup_gix ON orders USING GIST (pickup);

-- ---------------------------------------------------------------------------
-- Immutable order audit trail
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS order_events (
    seq         bigserial PRIMARY KEY,
    id          uuid NOT NULL UNIQUE,
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    order_id    uuid NOT NULL,
    from_status text,
    to_status   text NOT NULL,
    actor_role  text NOT NULL,
    actor_id    text NOT NULL DEFAULT '',
    metadata    jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT order_events_order_fk
        FOREIGN KEY (tenant_id, order_id) REFERENCES orders (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS order_events_order_idx ON order_events (tenant_id, order_id, seq);

-- ---------------------------------------------------------------------------
-- Location history (route replay). Retention is enforced by the worker.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS driver_location_history (
    id          bigserial PRIMARY KEY,
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    driver_id   uuid NOT NULL,
    lat         double precision NOT NULL,
    lng         double precision NOT NULL,
    heading     double precision NOT NULL DEFAULT 0,
    speed_mps   double precision NOT NULL DEFAULT 0,
    ping_ts     timestamptz NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT dlh_driver_tenant_fk
        FOREIGN KEY (tenant_id, driver_id) REFERENCES drivers (tenant_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS dlh_driver_time_idx
    ON driver_location_history (tenant_id, driver_id, ping_ts DESC);

-- ---------------------------------------------------------------------------
-- Flushed usage aggregates (live counters live in Redis)
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS usage_daily (
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    day        date NOT NULL,
    metric     text NOT NULL,
    quantity   bigint NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, day, metric)
);

-- ---------------------------------------------------------------------------
-- Webhooks
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS webhook_endpoints (
    id         uuid PRIMARY KEY,
    tenant_id  uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    url        text NOT NULL,
    secret     text NOT NULL,
    events     text[] NOT NULL DEFAULT '{}',
    active     boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS webhook_endpoints_tenant_idx ON webhook_endpoints (tenant_id);

CREATE TABLE IF NOT EXISTS notification_log (
    id          uuid PRIMARY KEY,
    tenant_id   uuid NOT NULL REFERENCES tenants (id) ON DELETE CASCADE,
    endpoint_id uuid,
    event_type  text NOT NULL,
    status      text NOT NULL,
    attempts    integer NOT NULL DEFAULT 0,
    last_error  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Row-level security
-- ---------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION app_tenant_id() RETURNS uuid
    LANGUAGE sql STABLE AS $$
    SELECT NULLIF(current_setting('app.tenant_id', true), '')::uuid
$$;

ALTER TABLE tenants ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenants FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS tenants_select ON tenants;
CREATE POLICY tenants_select ON tenants FOR SELECT
    USING (id = app_tenant_id() OR current_setting('app.platform', true) = 'v1');
DROP POLICY IF EXISTS tenants_insert ON tenants;
CREATE POLICY tenants_insert ON tenants FOR INSERT WITH CHECK (true);
DROP POLICY IF EXISTS tenants_update ON tenants;
CREATE POLICY tenants_update ON tenants FOR UPDATE
    USING (id = app_tenant_id()) WITH CHECK (id = app_tenant_id());

-- Generic tenant isolation for all tenant_id-bearing tables.
DO $$
DECLARE
    tbl text;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'drivers', 'orders', 'order_events', 'driver_location_history',
        'usage_daily', 'webhook_endpoints', 'notification_log'
    ] LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tbl);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', tbl);
        EXECUTE format('DROP POLICY IF EXISTS %I ON %I', tbl || '_tenant_isolation', tbl);
        EXECUTE format(
            'CREATE POLICY %I ON %I USING (tenant_id = app_tenant_id()) WITH CHECK (tenant_id = app_tenant_id())',
            tbl || '_tenant_isolation', tbl
        );
    END LOOP;
END $$;

-- api_keys has the generic policy plus two narrowly scoped credential paths.
ALTER TABLE api_keys ENABLE ROW LEVEL SECURITY;
ALTER TABLE api_keys FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS api_keys_tenant_isolation ON api_keys;
CREATE POLICY api_keys_tenant_isolation ON api_keys
    USING (tenant_id = app_tenant_id()) WITH CHECK (tenant_id = app_tenant_id());
DROP POLICY IF EXISTS api_keys_auth_lookup ON api_keys;
CREATE POLICY api_keys_auth_lookup ON api_keys FOR SELECT
    USING (current_setting('app.auth_lookup', true) = 'v1');
DROP POLICY IF EXISTS api_keys_auth_touch ON api_keys;
CREATE POLICY api_keys_auth_touch ON api_keys FOR UPDATE
    USING (id = NULLIF(current_setting('app.auth_touch_key', true), '')::uuid)
    WITH CHECK (id = NULLIF(current_setting('app.auth_touch_key', true), '')::uuid);

-- ---------------------------------------------------------------------------
-- SECURITY DEFINER functions for the only cross-tenant lookups
-- ---------------------------------------------------------------------------
CREATE OR REPLACE FUNCTION lookup_api_key(p_hash bytea)
RETURNS TABLE (
    key_id             uuid,
    tenant_id          uuid,
    role               text,
    driver_id          uuid,
    revoked            boolean,
    name               text,
    prefix             text,
    created_at         timestamptz,
    last_used_at       timestamptz,
    tenant_slug        text,
    tenant_status      text,
    rate_limit_per_min integer
)
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    PERFORM set_config('app.auth_lookup', 'v1', true);
    RETURN QUERY
        SELECT k.id, k.tenant_id, k.role, k.driver_id, (k.revoked_at IS NOT NULL),
               k.name, k.key_prefix, k.created_at, k.last_used_at,
               t.slug, t.status, t.rate_limit_per_min
        FROM api_keys k
        JOIN tenants t ON t.id = k.tenant_id
        WHERE k.key_hash = p_hash;
END $$;

CREATE OR REPLACE FUNCTION touch_api_key(p_id uuid) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    PERFORM set_config('app.auth_touch_key', p_id::text, true);
    UPDATE api_keys SET last_used_at = now() WHERE id = p_id;
END $$;

CREATE OR REPLACE FUNCTION platform_list_tenant_ids() RETURNS SETOF uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path = public, pg_temp AS $$
BEGIN
    PERFORM set_config('app.platform', 'v1', true);
    RETURN QUERY SELECT id FROM tenants ORDER BY created_at;
END $$;

-- NOTE: for a split-role production deployment, revoke EXECUTE from PUBLIC and
-- grant only to the application role. This single-role compose setup leaves the
-- defaults so `waypoint` can authenticate.
