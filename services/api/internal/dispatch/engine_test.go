package dispatch

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/fakes"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
)

var (
	baseTime = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	pickup   = core.Point{Lat: 37.7749, Lng: -122.4194}
	dropoff  = core.Point{Lat: 37.8044, Lng: -122.2712}
)

type harness struct {
	engine *Engine
	repo   *fakes.Repo
	geo    *fakes.Geo
	locker *fakes.Locker
	broker *fakes.Broker
	meter  *fakes.Meter
	clock  *fakes.Clock
	tenant core.Tenant
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	clock := fakes.NewClock(baseTime)
	repo := fakes.NewRepo(clock)
	geo := fakes.NewGeo(clock)
	locker := fakes.NewLocker()
	broker := fakes.NewBroker()
	meter := fakes.NewMeter()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	engine := NewEngine(repo, geo, locker, broker, nil, meter,
		metrics.New("test", "test", "test"), clock, logger, Config{
			RadiusMeters:   5000,
			MaxCandidates:  25,
			StaleAfter:     90 * time.Second,
			LockTTL:        8 * time.Second,
			MaxAttempts:    10,
			BaseFareCents:  250,
			PerKMCents:     120,
			PerMinuteCents: 25,
		})

	tenant := core.Tenant{
		ID: "tenant-a", Slug: "alpha", Name: "Alpha Fleet", Plan: "standard",
		RateLimitPerMin: 600, Status: core.TenantStatusActive, CreatedAt: baseTime,
	}
	if err := repo.CreateTenant(context.Background(), tenant); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	return &harness{engine: engine, repo: repo, geo: geo, locker: locker,
		broker: broker, meter: meter, clock: clock, tenant: tenant}
}

func (h *harness) addDriver(t *testing.T, tenantID, id string, p core.Point, lastSeen time.Time, available bool) core.Driver {
	t.Helper()
	d := core.Driver{
		ID: id, TenantID: tenantID, Name: "Driver " + id, Phone: "+1555" + id,
		VehicleType: "sedan", Status: core.DriverAvailable, CreatedAt: baseTime,
	}
	if err := h.repo.CreateDriver(context.Background(), d); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	h.addGeo(t, tenantID, id, p, lastSeen, available)
	if !available {
		if err := h.repo.MarkDriverOffline(context.Background(), tenantID, id); err != nil {
			t.Fatalf("mark offline: %v", err)
		}
	}
	return d
}

func (h *harness) addGeo(t *testing.T, tenantID, id string, p core.Point, lastSeen time.Time, available bool) {
	t.Helper()
	if err := h.geo.Upsert(context.Background(), tenantID, id, p, 90, 10, available, lastSeen); err != nil {
		t.Fatalf("geo upsert: %v", err)
	}
}

func (h *harness) createOrder(t *testing.T, name, idem string) (core.Order, bool) {
	t.Helper()
	order, matched, err := h.engine.CreateOrder(context.Background(), h.tenant.ID, CreateOrderInput{
		CustomerName: name, Pickup: pickup, Dropoff: dropoff, IdempotencyKey: idem,
	}, core.Actor{Role: core.RoleDispatcher, ID: "dispatcher-1"})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	return order, matched
}

func TestConcurrentDispatchNeverDoubleBooks(t *testing.T) {
	h := newHarness(t)
	const drivers = 5
	const orders = 24
	for i := 0; i < drivers; i++ {
		h.addDriver(t, h.tenant.ID, "drv-"+string(rune('a'+i)), core.Point{
			Lat: pickup.Lat + 0.001*float64(i+1), Lng: pickup.Lng + 0.001*float64(i+1),
		}, baseTime.Add(-5*time.Second), true)
	}

	var wg sync.WaitGroup
	results := make(chan core.Order, orders)
	for i := 0; i < orders; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			order, _, err := h.engine.CreateOrder(context.Background(), h.tenant.ID, CreateOrderInput{
				CustomerName: "customer-" + string(rune('A'+i)),
				Pickup:       pickup, Dropoff: dropoff,
			}, core.Actor{Role: core.RoleDispatcher, ID: "dispatcher"})
			if err != nil {
				t.Errorf("concurrent create error: %v", err)
				return
			}
			results <- order
		}(i)
	}
	wg.Wait()
	close(results)

	assignedCount := 0
	byDriver := map[string]int{}
	for order := range results {
		if order.Status == core.OrderAssigned {
			assignedCount++
			if order.AssignedDriverID == nil {
				t.Fatal("assigned order has no driver")
			}
			byDriver[*order.AssignedDriverID]++
		}
	}
	if assignedCount != drivers {
		t.Fatalf("assigned %d orders, want exactly %d", assignedCount, drivers)
	}
	for driverID, count := range byDriver {
		if count != 1 {
			t.Fatalf("driver %s assigned %d orders (double booking)", driverID, count)
		}
	}

	// Cross-check through the repository independently of returned values.
	all, err := h.repo.ListOrders(context.Background(), h.tenant.ID, core.OrderFilter{})
	if err != nil {
		t.Fatal(err)
	}
	active := map[string]int{}
	searching := 0
	for _, o := range all {
		switch o.Status {
		case core.OrderAssigned:
			active[*o.AssignedDriverID]++
		case core.OrderSearching:
			searching++
		}
	}
	if len(active) != drivers || searching != orders-drivers {
		t.Fatalf("active=%d searching=%d, want %d/%d", len(active), searching, drivers, orders-drivers)
	}
	for id, n := range active {
		if n != 1 {
			t.Fatalf("double assignment persisted for %s: %d", id, n)
		}
	}
}

func TestGeospatialMatchingIgnoresStaleAndDistantDrivers(t *testing.T) {
	h := newHarness(t)
	// Nearest driver is stale; farther driver is fresh; one driver is outside radius.
	h.addDriver(t, h.tenant.ID, "stale-near", core.Point{Lat: pickup.Lat + 0.0005, Lng: pickup.Lng}, baseTime.Add(-10*time.Minute), true)
	h.addDriver(t, h.tenant.ID, "fresh-far", core.Point{Lat: pickup.Lat + 0.01, Lng: pickup.Lng}, baseTime.Add(-2*time.Second), true)
	h.addDriver(t, h.tenant.ID, "too-distant", core.Point{Lat: pickup.Lat + 0.2, Lng: pickup.Lng}, baseTime.Add(-2*time.Second), true)

	order, matched := h.createOrder(t, "Ada", "")
	if !matched || order.Status != core.OrderAssigned {
		t.Fatalf("expected assignment, got %s matched=%v", order.Status, matched)
	}
	if order.AssignedDriverID == nil || *order.AssignedDriverID != "fresh-far" {
		t.Fatalf("assigned %v, want fresh-far", order.AssignedDriverID)
	}
	if order.ETASeconds <= 0 || order.SurgeMultiplier < 1 || order.FareCents <= 0 {
		t.Fatalf("quote not computed: %+v", order)
	}
}

func TestStaleOnlyDriversLeavesOrderSearching(t *testing.T) {
	h := newHarness(t)
	h.addDriver(t, h.tenant.ID, "stale-1", pickup, baseTime.Add(-5*time.Minute), true)
	order, matched := h.createOrder(t, "Grace", "")
	if matched || order.Status != core.OrderSearching {
		t.Fatalf("expected SEARCHING, got %s matched=%v", order.Status, matched)
	}
	var assigned int64
	for _, v := range h.meterSnapshot(t) {
		assigned += v
	}
	if assigned != 0 {
		t.Fatalf("expected no billable dispatch, got %d", assigned)
	}
}

func (h *harness) meterSnapshot(t *testing.T) map[string]int64 {
	t.Helper()
	snap, err := h.meter.Snapshot(context.Background(), h.tenant.ID, baseTime.Format("2006-01-02"))
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestTenantIsolationInMatching(t *testing.T) {
	h := newHarness(t)
	other := core.Tenant{ID: "tenant-b", Slug: "beta", Name: "Beta", Plan: "standard",
		RateLimitPerMin: 600, Status: core.TenantStatusActive, CreatedAt: baseTime}
	if err := h.repo.CreateTenant(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	h.addDriver(t, other.ID, "b-driver", pickup, baseTime.Add(-time.Second), true)

	order, matched := h.createOrder(t, "Linus", "")
	if matched {
		t.Fatal("tenant A order matched a tenant B driver")
	}
	if order.Status != core.OrderSearching {
		t.Fatalf("expected SEARCHING, got %s", order.Status)
	}

	// The same driver is still available for its own tenant.
	h.addDriver(t, other.ID, "b-driver-2", pickup, baseTime.Add(-time.Second), true)
	if err := h.repo.ReleaseDriver(context.Background(), other.ID, "b-driver", baseTime); err != nil {
		t.Fatal(err)
	}
	otherOrder, _, err := h.engine.CreateOrder(context.Background(), other.ID, CreateOrderInput{
		CustomerName: "Beta customer", Pickup: pickup, Dropoff: dropoff,
	}, core.Actor{Role: core.RoleDispatcher, ID: "b-dispatcher"})
	if err != nil {
		t.Fatal(err)
	}
	if otherOrder.TenantID != other.ID || otherOrder.Status != core.OrderAssigned {
		t.Fatalf("expected tenant B assignment, got %s tenant=%s", otherOrder.Status, otherOrder.TenantID)
	}
}

func TestLockContentionFallsBackToNextDriver(t *testing.T) {
	h := newHarness(t)
	h.addDriver(t, h.tenant.ID, "closest", core.Point{Lat: pickup.Lat + 0.0002, Lng: pickup.Lng}, baseTime.Add(-time.Second), true)
	h.addDriver(t, h.tenant.ID, "second", core.Point{Lat: pickup.Lat + 0.002, Lng: pickup.Lng}, baseTime.Add(-time.Second), true)

	release, ok, err := h.locker.Acquire(context.Background(), core.DriverLockKey(h.tenant.ID, "closest"), time.Minute)
	if err != nil || !ok {
		t.Fatalf("acquire: %v %v", ok, err)
	}
	defer func() { _ = release(context.Background()) }()

	order, matched := h.createOrder(t, "Margaret", "")
	if !matched || order.AssignedDriverID == nil || *order.AssignedDriverID != "second" {
		t.Fatalf("expected fallback to second driver, got %v matched=%v", order.AssignedDriverID, matched)
	}
}

func TestIdempotentOrderCreation(t *testing.T) {
	h := newHarness(t)
	h.addDriver(t, h.tenant.ID, "drv-1", pickup, baseTime.Add(-time.Second), true)

	first, matched := h.createOrder(t, "Katherine", "idem-123")
	if !matched {
		t.Fatal("expected first order to match")
	}
	second, matchedAgain := h.createOrder(t, "Katherine", "idem-123")
	if first.ID != second.ID || !matchedAgain {
		t.Fatalf("idempotent replay returned different order: %s vs %s", first.ID, second.ID)
	}

	_, _, err := h.engine.CreateOrder(context.Background(), h.tenant.ID, CreateOrderInput{
		CustomerName: "Someone else", Pickup: pickup, Dropoff: dropoff, IdempotencyKey: "idem-123",
	}, core.Actor{Role: core.RoleDispatcher, ID: "dispatcher"})
	if !errors.Is(err, core.ErrIdempotencyConflict) {
		t.Fatalf("expected idempotency conflict, got %v", err)
	}
}

func TestOrderLifecycleReleasesDriver(t *testing.T) {
	h := newHarness(t)
	h.addDriver(t, h.tenant.ID, "drv-1", pickup, baseTime.Add(-time.Second), true)

	order, matched := h.createOrder(t, "Alan", "")
	if !matched {
		t.Fatal("expected assignment")
	}
	actor := core.Actor{Role: core.RoleDispatcher, ID: "dispatcher"}

	for _, to := range []core.OrderStatus{core.OrderPickedUp, core.OrderInTransit, core.OrderCompleted} {
		if _, err := h.engine.Transition(context.Background(), h.tenant.ID, order.ID, to, "", actor); err != nil {
			t.Fatalf("transition to %s: %v", to, err)
		}
	}
	if _, err := h.engine.Transition(context.Background(), h.tenant.ID, order.ID, core.OrderCancelled, "late", actor); !errors.Is(err, core.ErrInvalidTransition) {
		t.Fatalf("completed -> cancelled should fail, got %v", err)
	}

	driver, err := h.repo.GetDriver(context.Background(), h.tenant.ID, "drv-1")
	if err != nil {
		t.Fatal(err)
	}
	if driver.Status != core.DriverAvailable {
		t.Fatalf("driver status = %s, want available after completion", driver.Status)
	}
	// Driver can take a new order without another ping.
	if _, matched := h.createOrder(t, "Barbara", ""); !matched {
		t.Fatal("released driver should be matchable again")
	}
}

func TestInvalidTransitionRejected(t *testing.T) {
	h := newHarness(t)
	order, matched := h.createOrder(t, "Edsger", "")
	if matched || order.Status != core.OrderSearching {
		t.Fatalf("expected searching order, got %s", order.Status)
	}
	_, err := h.engine.Transition(context.Background(), h.tenant.ID, order.ID, core.OrderCompleted, "", core.Actor{Role: core.RoleDispatcher, ID: "d"})
	if !errors.Is(err, core.ErrInvalidTransition) {
		t.Fatalf("SEARCHING -> COMPLETED should be invalid, got %v", err)
	}
	if _, err := h.engine.Transition(context.Background(), h.tenant.ID, order.ID, core.OrderCancelled, "customer no-show", core.Actor{Role: core.RoleDispatcher, ID: "d"}); err != nil {
		t.Fatalf("cancel should succeed: %v", err)
	}
	events, err := h.repo.ListOrderEvents(context.Background(), h.tenant.ID, order.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 audit events (CREATED->SEARCHING, ->CANCELLED), got %d", len(events))
	}
}

func TestCrossTenantOrderLookupFails(t *testing.T) {
	h := newHarness(t)
	order, _ := h.createOrder(t, "Frank", "")
	if _, err := h.repo.GetOrder(context.Background(), "tenant-b", order.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("cross-tenant read should be not found, got %v", err)
	}
}
