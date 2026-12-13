//go:build integration

// These tests exercise the real Postgres/PostGIS and Redis adapters. They are
// opt-in because they need the compose datastores:
//
//	docker compose up -d postgres redis
//	TEST_DATABASE_URL=postgres://waypoint:waypoint-dev-password@localhost:5432/waypoint?sslmode=disable \
//	TEST_REDIS_ADDR=localhost:6379 \
//	go test -tags=integration -race ./internal/store/postgres
package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/auth"
	"github.com/waypoint/fleet-dispatch/services/api/internal/broker"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/geo"
	"github.com/waypoint/fleet-dispatch/services/api/internal/lock"
	"github.com/waypoint/fleet-dispatch/services/api/internal/store/migrations"
	"github.com/waypoint/fleet-dispatch/services/api/internal/store/postgres"
)

func integrationContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; start postgres and set the DSN to run integration tests")
	}
	ctx := integrationContext(t)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping postgres: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := migrations.Run(ctx, pool, nil); err != nil {
		t.Fatalf("run migrations: %v", err)
	}
	return pool
}

func testRedis(t *testing.T) *redis.Client {
	t.Helper()
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_REDIS_ADDR is not set; start redis and set the address to run integration tests")
	}
	ctx := integrationContext(t)
	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: os.Getenv("TEST_REDIS_PASSWORD"),
	})
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		t.Fatalf("ping redis: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestPostgresTenantIsolationAndRLS(t *testing.T) {
	pool := testPool(t)
	ctx := integrationContext(t)
	repo := postgres.New(pool, core.SystemClock{})
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]

	tenantA := core.Tenant{
		ID: uuid.NewString(), Slug: "it-alpha-" + suffix, Name: "Integration Alpha",
		Plan: "standard", RateLimitPerMin: 600, Status: core.TenantStatusActive,
		CreatedAt: time.Now().UTC(),
	}
	tenantB := core.Tenant{
		ID: uuid.NewString(), Slug: "it-beta-" + suffix, Name: "Integration Beta",
		Plan: "standard", RateLimitPerMin: 600, Status: core.TenantStatusActive,
		CreatedAt: time.Now().UTC(),
	}
	for _, tenant := range []core.Tenant{tenantA, tenantB} {
		if err := repo.CreateTenant(ctx, tenant); err != nil {
			t.Fatalf("create tenant %s: %v", tenant.Slug, err)
		}
	}

	// The compose superuser bypasses RLS even with FORCE, so exercise the
	// policies through a dedicated non-superuser role, as production does.
	rlsPool := restrictedPool(t, pool, "it_rls_"+suffix)
	repo = postgres.New(rlsPool, core.SystemClock{})

	driverA := core.Driver{
		ID: uuid.NewString(), TenantID: tenantA.ID, Name: "Alpha Driver",
		Phone: "+1415555" + suffix[:4], VehicleType: "sedan", Status: core.DriverAvailable,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	driverB := core.Driver{
		ID: uuid.NewString(), TenantID: tenantB.ID, Name: "Beta Driver",
		Phone: "+1415555" + suffix[:4], VehicleType: "suv", Status: core.DriverAvailable,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := repo.CreateDriver(ctx, driverA); err != nil {
		t.Fatalf("create driver A: %v", err)
	}
	if err := repo.CreateDriver(ctx, driverB); err != nil {
		t.Fatalf("create driver B: %v", err)
	}

	// No tenant context: FORCE RLS must hide both rows even from the table owner.
	var visible int
	if err := rlsPool.QueryRow(ctx,
		`SELECT count(*) FROM drivers WHERE tenant_id = ANY($1::uuid[])`,
		[]string{tenantA.ID, tenantB.ID}).Scan(&visible); err != nil {
		t.Fatalf("scan global count: %v", err)
	}
	if visible != 0 {
		t.Fatalf("drivers visible without tenant context = %d, want 0", visible)
	}

	// Tenant context sees exactly its own row.
	visibleA, err := tenantScopedCount(ctx, rlsPool, tenantA.ID,
		`SELECT count(*) FROM drivers WHERE tenant_id = ANY($1::uuid[])`, []string{tenantA.ID, tenantB.ID})
	if err != nil {
		t.Fatalf("tenant A count: %v", err)
	}
	if visibleA != 1 {
		t.Fatalf("tenant A sees %d drivers, want 1", visibleA)
	}
	visibleB, err := tenantScopedCount(ctx, rlsPool, tenantB.ID,
		`SELECT count(*) FROM drivers WHERE tenant_id = ANY($1::uuid[])`, []string{tenantA.ID, tenantB.ID})
	if err != nil {
		t.Fatalf("tenant B count: %v", err)
	}
	if visibleB != 1 {
		t.Fatalf("tenant B sees %d drivers, want 1", visibleB)
	}

	// A cross-tenant insert under tenant A's context is rejected by WITH CHECK.
	err = withTenantTx(ctx, rlsPool, tenantA.ID, func(tx pgx.Tx) error {
		_, execErr := tx.Exec(ctx, `
			INSERT INTO drivers (id, tenant_id, name, phone, vehicle_type, status, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
			uuid.NewString(), tenantB.ID, "Injected", "+1415555"+suffix[:4]+"x", "sedan",
			core.DriverAvailable, time.Now().UTC())
		return execErr
	})
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("cross-tenant insert error = %v, want RLS violation 42501", err)
	}

	// Credential authentication is a scoped SECURITY DEFINER path and works
	// without a tenant setting, without exposing unrelated rows.
	plaintext, key, err := auth.GenerateAPIKey(tenantA.ID, "integration key", core.RoleAdmin, nil, time.Now().UTC())
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	if err := repo.CreateAPIKey(ctx, key); err != nil {
		t.Fatalf("create key: %v", err)
	}
	foundKey, foundTenant, err := repo.LookupAPIKey(ctx, auth.HashAPIKey(plaintext))
	if err != nil {
		t.Fatalf("lookup key: %v", err)
	}
	if foundKey.ID != key.ID || foundTenant.ID != tenantA.ID {
		t.Fatalf("lookup returned key=%s tenant=%s", foundKey.ID, foundTenant.ID)
	}
	if err := repo.TouchAPIKey(ctx, key.ID); err != nil {
		t.Fatalf("touch key: %v", err)
	}

	if err := repo.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if err := repo.SchemaReady(ctx); err != nil {
		t.Fatalf("schema ready: %v", err)
	}
}

func tenantScopedCount(ctx context.Context, pool *pgxpool.Pool, tenantID, query string, args ...any) (int, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return 0, err
	}
	var count int
	if err := tx.QueryRow(ctx, query, args...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// restrictedPool creates a non-superuser, non-BYPASSRLS role and a pool whose
// connections SET ROLE to it, so FORCE ROW LEVEL SECURITY actually applies.
// The compose superuser would otherwise bypass every policy.
func restrictedPool(t *testing.T, admin *pgxpool.Pool, role string) *pgxpool.Pool {
	t.Helper()
	ctx := integrationContext(t)
	dsn := os.Getenv("TEST_DATABASE_URL")
	ident := pgx.Identifier{role}.Sanitize()

	statements := []string{
		"DROP ROLE IF EXISTS " + ident,
		"CREATE ROLE " + ident + " NOLOGIN NOSUPERUSER NOBYPASSRLS",
		"GRANT USAGE ON SCHEMA public TO " + ident,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO " + ident,
		"GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO " + ident,
		"GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA public TO " + ident,
	}
	for _, statement := range statements {
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatalf("prepare restricted role (%s): %v", statement, err)
		}
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	cfg.MaxConns = 4
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET ROLE "+ident)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("create restricted pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping restricted pool: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanupCtx, "DROP OWNED BY "+ident+" CASCADE"); err != nil {
			t.Logf("drop owned by %s: %v", role, err)
		}
		if _, err := admin.Exec(cleanupCtx, "DROP ROLE IF EXISTS "+ident); err != nil {
			t.Logf("drop role %s: %v", role, err)
		}
	})
	return pool
}

func withTenantTx(ctx context.Context, pool *pgxpool.Pool, tenantID string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
			return err
		}
		return fn(tx)
	})
}

func TestPostgresOrderLifecycleAndAssignment(t *testing.T) {
	pool := testPool(t)
	ctx := integrationContext(t)
	admin := postgres.New(pool, core.SystemClock{})
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]

	tenant := core.Tenant{
		ID: uuid.NewString(), Slug: "it-orders-" + suffix, Name: "Integration Orders",
		Plan: "standard", RateLimitPerMin: 600, Status: core.TenantStatusActive,
		CreatedAt: time.Now().UTC(),
	}
	if err := admin.CreateTenant(ctx, tenant); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	repo := postgres.New(restrictedPool(t, pool, "it_ord_"+suffix), core.SystemClock{})

	driver := core.Driver{
		ID: uuid.NewString(), TenantID: tenant.ID, Name: "Order Driver",
		Phone: "+1415555" + suffix[:4], VehicleType: "sedan", Status: core.DriverAvailable,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := repo.CreateDriver(ctx, driver); err != nil {
		t.Fatalf("create driver: %v", err)
	}

	now := time.Now().UTC()
	order := core.Order{
		ID: uuid.NewString(), TenantID: tenant.ID, CustomerName: "Lifecycle Customer",
		Status: core.OrderCreated, Pickup: core.Point{Lat: 37.7752, Lng: -122.418},
		Dropoff: core.Point{Lat: 37.802, Lng: -122.418}, SurgeMultiplier: 1,
		IdempotencyKey: "it-" + suffix, CreatedAt: now, UpdatedAt: now,
	}
	if err := repo.CreateOrder(ctx, order); err != nil {
		t.Fatalf("create order: %v", err)
	}
	actor := core.Actor{Role: core.RoleDispatcher, ID: "integration"}

	// This exercises the UPDATE parameter list: the unused actor id previously
	// made Postgres reject the statement with "could not determine data type".
	searching, changed, err := repo.TransitionOrder(ctx, tenant.ID, order.ID,
		core.OrderCreated, core.OrderSearching, actor, "")
	if err != nil {
		t.Fatalf("created -> searching: %v", err)
	}
	if !changed || searching.Status != core.OrderSearching {
		t.Fatalf("transition result changed=%v status=%s", changed, searching.Status)
	}

	attempts, err := repo.IncrementDispatchAttempts(ctx, tenant.ID, order.ID)
	if err != nil || attempts != 1 {
		t.Fatalf("increment attempts = %d, err=%v", attempts, err)
	}
	attempts, err = repo.IncrementDispatchAttempts(ctx, tenant.ID, order.ID)
	if err != nil || attempts != 2 {
		t.Fatalf("second increment attempts = %d, err=%v", attempts, err)
	}

	quote := core.DispatchQuote{
		DriverID: driver.ID, TripDistanceMeters: 2400, ETASeconds: 390,
		SurgeMultiplier: 1.2, FareCents: 1850,
	}
	assigned, ok, err := repo.AssignOrder(ctx, tenant.ID, order.ID, driver.ID, quote)
	if err != nil {
		t.Fatalf("assign order: %v", err)
	}
	if !ok || assigned.Status != core.OrderAssigned || assigned.AssignedDriverID == nil ||
		*assigned.AssignedDriverID != driver.ID {
		t.Fatalf("assignment result ok=%v order=%+v", ok, assigned)
	}
	if assigned.ETASeconds != quote.ETASeconds || assigned.SurgeMultiplier != quote.SurgeMultiplier ||
		assigned.FareCents != quote.FareCents {
		t.Fatalf("quote not persisted: %+v", assigned)
	}

	// The order CAS must reject a second assignment even if a caller retries.
	if _, second, err := repo.AssignOrder(ctx, tenant.ID, order.ID, driver.ID, quote); err != nil || second {
		t.Fatalf("second assignment ok=%v err=%v, want false/nil", second, err)
	}
	busyDriver, err := repo.GetDriver(ctx, tenant.ID, driver.ID)
	if err != nil {
		t.Fatalf("get busy driver: %v", err)
	}
	if busyDriver.Status != core.DriverBusy {
		t.Fatalf("driver status = %s, want busy", busyDriver.Status)
	}

	for _, to := range []core.OrderStatus{core.OrderPickedUp, core.OrderInTransit, core.OrderCompleted} {
		order, changed, err := repo.TransitionOrder(ctx, tenant.ID, order.ID, assigned.Status, to, actor, "")
		if err != nil {
			t.Fatalf("transition -> %s: %v", to, err)
		}
		if !changed || order.Status != to {
			t.Fatalf("transition to %s changed=%v status=%s", to, changed, order.Status)
		}
		assigned = order
	}
	if assigned.CompletedAt == nil {
		t.Fatal("completed_at was not set")
	}

	availableDriver, err := repo.GetDriver(ctx, tenant.ID, driver.ID)
	if err != nil {
		t.Fatalf("get driver: %v", err)
	}
	if availableDriver.Status != core.DriverAvailable {
		t.Fatalf("driver status after completion = %s, want available", availableDriver.Status)
	}

	events, err := repo.ListOrderEvents(ctx, tenant.ID, order.ID)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	if len(events) != 5 {
		t.Fatalf("events = %d, want 5", len(events))
	}

	found, ok, err := repo.FindOrderByIdempotencyKey(ctx, tenant.ID, order.IdempotencyKey)
	if err != nil || !ok || found.ID != order.ID {
		t.Fatalf("idempotency lookup ok=%v err=%v id=%s", ok, err, found.ID)
	}
}

func TestRedisGeoLockAndPubSub(t *testing.T) {
	client := testRedis(t)
	ctx := integrationContext(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	tenantA := "it-redis-a-" + suffix
	tenantB := "it-redis-b-" + suffix

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, tenant := range []string{tenantA, tenantB} {
			for _, driver := range []string{"a1", "a2", "a3", "b1"} {
				_ = client.Del(cleanupCtx, core.DriverStateKey(tenant, driver)).Err()
			}
			_ = client.Del(cleanupCtx, core.GeoKey(tenant), core.HeartbeatKey(tenant)).Err()
		}
	})

	index := geo.New(client, core.SystemClock{})
	now := time.Now().UTC()
	center := core.Point{Lat: 37.7749, Lng: -122.4194}
	near := core.Point{Lat: 37.7849, Lng: -122.4194}

	if err := index.Upsert(ctx, tenantA, "a1", center, 90, 8, true, now); err != nil {
		t.Fatalf("upsert a1: %v", err)
	}
	if err := index.Upsert(ctx, tenantA, "a2", near, 0, 6, true, now); err != nil {
		t.Fatalf("upsert a2: %v", err)
	}
	if err := index.Upsert(ctx, tenantA, "a3", center, 0, 0, true, now.Add(-10*time.Minute)); err != nil {
		t.Fatalf("upsert a3: %v", err)
	}
	if err := index.Upsert(ctx, tenantB, "b1", center, 0, 0, true, now); err != nil {
		t.Fatalf("upsert b1: %v", err)
	}

	candidates, err := index.Nearby(ctx, tenantA, center, 5000, 10)
	if err != nil {
		t.Fatalf("nearby: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("nearby candidates = %d, want 3", len(candidates))
	}
	for _, candidate := range candidates {
		if candidate.DriverID == "b1" {
			t.Fatal("tenant B driver leaked into tenant A geo results")
		}
	}
	if candidates[0].DriverID != "a1" || candidates[0].DistanceMeters > 2 {
		t.Fatalf("nearest candidate = %+v, want a1 at ~0m", candidates[0])
	}

	stale, err := index.StaleDrivers(ctx, tenantA, now.Add(-5*time.Minute))
	if err != nil {
		t.Fatalf("stale drivers: %v", err)
	}
	if len(stale) != 1 || stale[0] != "a3" {
		t.Fatalf("stale drivers = %v, want [a3]", stale)
	}
	active, err := index.ActiveCount(ctx, tenantA, 5*time.Minute)
	if err != nil {
		t.Fatalf("active count: %v", err)
	}
	if active != 2 {
		t.Fatalf("active drivers = %d, want 2", active)
	}

	if err := index.SetAvailable(ctx, tenantA, "a1", false); err != nil {
		t.Fatalf("set unavailable: %v", err)
	}
	candidates, err = index.Nearby(ctx, tenantA, center, 5000, 10)
	if err != nil {
		t.Fatalf("nearby after availability: %v", err)
	}
	for _, candidate := range candidates {
		if candidate.DriverID == "a1" && candidate.Available {
			t.Fatal("a1 should be unavailable")
		}
	}

	locker := lock.New(client)
	release, ok, err := locker.Acquire(ctx, core.DriverLockKey(tenantA, "a1"), 5*time.Second)
	if err != nil || !ok {
		t.Fatalf("first lock acquire ok=%v err=%v", ok, err)
	}
	if _, second, err := locker.Acquire(ctx, core.DriverLockKey(tenantA, "a1"), 5*time.Second); err != nil || second {
		t.Fatalf("second lock acquire ok=%v err=%v, want false/nil", second, err)
	}
	if err := release(ctx); err != nil {
		t.Fatalf("release lock: %v", err)
	}
	releaseAgain, ok, err := locker.Acquire(ctx, core.DriverLockKey(tenantA, "a1"), 5*time.Second)
	if err != nil || !ok {
		t.Fatalf("reacquire ok=%v err=%v", ok, err)
	}
	_ = releaseAgain(ctx)

	live := broker.New(client, logger)
	eventsA, closeA, err := live.Subscribe(ctx, tenantA)
	if err != nil {
		t.Fatalf("subscribe A: %v", err)
	}
	defer closeA()
	eventsB, closeB, err := live.Subscribe(ctx, tenantB)
	if err != nil {
		t.Fatalf("subscribe B: %v", err)
	}
	defer closeB()

	eventA := core.Event{ID: uuid.NewString(), Type: core.EventOrderAssigned, TenantID: tenantA,
		OrderID: uuid.NewString(), OccurredAt: now, Payload: map[string]any{"status": "ASSIGNED"}}
	if err := live.Publish(ctx, tenantA, eventA); err != nil {
		t.Fatalf("publish A: %v", err)
	}
	select {
	case received := <-eventsA:
		if received.ID != eventA.ID {
			t.Fatalf("received event %s, want %s", received.ID, eventA.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tenant A event")
	}

	eventB := core.Event{ID: uuid.NewString(), Type: core.EventOrderAssigned, TenantID: tenantB,
		OrderID: uuid.NewString(), OccurredAt: now}
	if err := live.Publish(ctx, tenantB, eventB); err != nil {
		t.Fatalf("publish B: %v", err)
	}
	select {
	case received := <-eventsB:
		if received.ID != eventB.ID {
			t.Fatalf("received B event %s, want %s", received.ID, eventB.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tenant B event")
	}
	select {
	case leaked := <-eventsA:
		t.Fatalf("tenant A received tenant B event %s", leaked.ID)
	case <-time.After(300 * time.Millisecond):
	}

	if err := index.Remove(ctx, tenantA, "a2"); err != nil {
		t.Fatalf("remove a2: %v", err)
	}
	remaining, err := index.Nearby(ctx, tenantA, center, 5000, 10)
	if err != nil {
		t.Fatalf("nearby after remove: %v", err)
	}
	if len(remaining) != 2 {
		t.Fatalf("candidates after remove = %d, want 2", len(remaining))
	}
	if err := index.Health(ctx); err != nil {
		t.Fatalf("geo health: %v", err)
	}
	if err := client.Ping(ctx).Err(); err != nil {
		t.Fatalf("redis ping: %v", err)
	}
	fmt.Printf("integration redis tenant keys: %s, %s\n", tenantA, tenantB)
}
