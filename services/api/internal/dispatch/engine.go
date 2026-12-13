// Package dispatch implements nearest-driver matching. The correctness
// invariant is: a driver is assigned to at most one active order, and an order
// to at most one driver, even under concurrent dispatch from many API replicas.
//
// Three layers enforce it:
//  1. a short-lived Redis lock per driver (fast path, prevents thundering herd),
//  2. an atomic DB claim of the driver row (`status='available'` -> `'busy'`),
//  3. a compare-and-set order transition (`SEARCHING` -> `ASSIGNED`).
//
// Layers 2 and 3 execute in one PostgreSQL transaction, so even an expired lock
// cannot produce a double assignment.
package dispatch

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
)

// Config is the tunable matching policy.
type Config struct {
	RadiusMeters   float64
	MaxCandidates  int
	StaleAfter     time.Duration
	LockTTL        time.Duration
	MaxAttempts    int
	BaseFareCents  int64
	PerKMCents     int64
	PerMinuteCents int64
}

// CreateOrderInput is the validated payload for a new order.
type CreateOrderInput struct {
	ExternalRef    string
	CustomerName   string
	CustomerPhone  string
	Pickup         core.Point
	Dropoff        core.Point
	PickupAddress  string
	DropoffAddress string
	IdempotencyKey string
}

// Engine coordinates the repository, geo index, locks, broker and metering.
type Engine struct {
	repo    core.Repository
	geo     core.GeoIndex
	locker  core.Locker
	broker  core.Broker
	queue   core.TaskQueue
	meter   core.Meter
	metrics *metrics.Metrics
	clock   core.Clock
	logger  *slog.Logger
	cfg     Config
}

// NewEngine wires a dispatch engine. queue may be nil in tests.
func NewEngine(
	repo core.Repository, geo core.GeoIndex, locker core.Locker, broker core.Broker,
	queue core.TaskQueue, meter core.Meter, m *metrics.Metrics, clock core.Clock,
	logger *slog.Logger, cfg Config,
) *Engine {
	if clock == nil {
		clock = core.SystemClock{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		repo: repo, geo: geo, locker: locker, broker: broker, queue: queue,
		meter: meter, metrics: m, clock: clock, logger: logger, cfg: cfg,
	}
}

// ValidatePoint checks WGS84 bounds.
func ValidatePoint(p core.Point) error {
	if math.IsNaN(p.Lat) || math.IsNaN(p.Lng) ||
		p.Lat < -90 || p.Lat > 90 || p.Lng < -180 || p.Lng > 180 ||
		(p.Lat == 0 && p.Lng == 0) {
		return fmt.Errorf("%w: invalid coordinate (%v,%v)", core.ErrValidation, p.Lat, p.Lng)
	}
	return nil
}

// CreateOrder persists the order, enters SEARCHING, attempts matching, and
// returns matched=false with a 202-style result if no driver is currently free.
func (e *Engine) CreateOrder(ctx context.Context, tenantID string, in CreateOrderInput, actor core.Actor) (core.Order, bool, error) {
	if err := ValidatePoint(in.Pickup); err != nil {
		return core.Order{}, false, err
	}
	if err := ValidatePoint(in.Dropoff); err != nil {
		return core.Order{}, false, err
	}
	if in.CustomerName == "" {
		return core.Order{}, false, fmt.Errorf("%w: customer_name is required", core.ErrValidation)
	}
	if core.HaversineMeters(in.Pickup, in.Dropoff) < 20 {
		return core.Order{}, false, fmt.Errorf("%w: pickup and dropoff are too close", core.ErrValidation)
	}

	if in.IdempotencyKey != "" {
		existing, found, err := e.repo.FindOrderByIdempotencyKey(ctx, tenantID, in.IdempotencyKey)
		if err != nil {
			return core.Order{}, false, err
		}
		if found {
			if !sameRequest(existing, in) {
				return core.Order{}, false, core.ErrIdempotencyConflict
			}
			matched := existing.Status != core.OrderSearching && existing.Status != core.OrderCreated
			return existing, matched, nil
		}
	}

	now := e.clock.Now()
	order := core.Order{
		ID:              uuid.NewString(),
		TenantID:        tenantID,
		ExternalRef:     in.ExternalRef,
		CustomerName:    in.CustomerName,
		CustomerPhone:   in.CustomerPhone,
		Status:          core.OrderCreated,
		Pickup:          in.Pickup,
		Dropoff:         in.Dropoff,
		PickupAddress:   in.PickupAddress,
		DropoffAddress:  in.DropoffAddress,
		IdempotencyKey:  in.IdempotencyKey,
		SurgeMultiplier: 1,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := e.repo.CreateOrder(ctx, order); err != nil {
		return core.Order{}, false, err
	}
	order, ok, err := e.repo.TransitionOrder(ctx, tenantID, order.ID, core.OrderCreated, core.OrderSearching, actor, "")
	if err != nil || !ok {
		return core.Order{}, false, fmt.Errorf("enter searching: %w", err)
	}

	e.incrUsage(ctx, tenantID, core.UsageOrdersCreated, 1)
	e.publish(ctx, order, core.EventOrderCreated, map[string]any{
		"status": string(order.Status), "customer_name": order.CustomerName,
	})

	e.logger.InfoContext(ctx, "order created",
		"tenant_id", tenantID, "order_id", order.ID, "status", order.Status)

	updated, err := e.match(ctx, order)
	if err != nil {
		// The order is durably SEARCHING; surfacing a 500 would invite retries
		// that could duplicate work. Log, leave it to the retry matcher.
		e.logger.ErrorContext(ctx, "dispatch matching failed; left in SEARCHING",
			"tenant_id", tenantID, "order_id", order.ID, "err", err)
		e.metrics.DispatchAttempts.WithLabelValues("error").Inc()
		return order, false, nil
	}
	return updated, updated.Status == core.OrderAssigned, nil
}

// MatchExisting retries matching for an existing SEARCHING order (worker path).
func (e *Engine) MatchExisting(ctx context.Context, tenantID, orderID string) (core.Order, bool, error) {
	order, err := e.repo.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		return core.Order{}, false, err
	}
	if order.Status != core.OrderSearching {
		return order, false, nil
	}
	updated, err := e.match(ctx, order)
	if err != nil {
		return updated, false, err
	}
	return updated, updated.Status == core.OrderAssigned, nil
}

// match performs the atomic nearest-driver selection. It is safe to call
// concurrently: every losing attempt leaves the driver and order untouched.
func (e *Engine) match(ctx context.Context, order core.Order) (core.Order, error) {
	start := time.Now()
	defer func() { e.metrics.DispatchLatency.Observe(time.Since(start).Seconds()) }()

	attempts, err := e.repo.IncrementDispatchAttempts(ctx, order.TenantID, order.ID)
	if err != nil {
		return order, err
	}
	if e.cfg.MaxAttempts > 0 && attempts > e.cfg.MaxAttempts {
		e.metrics.DispatchAttempts.WithLabelValues("max_attempts").Inc()
		return order, fmt.Errorf("%w: max dispatch attempts reached", core.ErrConflict)
	}

	now := e.clock.Now()
	candidates, err := e.geo.Nearby(ctx, order.TenantID, order.Pickup, e.cfg.RadiusMeters, e.cfg.MaxCandidates)
	if err != nil {
		e.metrics.GeoMatchRequests.WithLabelValues("error").Inc()
		return order, fmt.Errorf("geo search: %w", err)
	}
	e.metrics.GeoMatchRequests.WithLabelValues("ok").Inc()
	e.metrics.GeoMatchCandidates.Observe(float64(len(candidates)))

	fresh := make([]core.Candidate, 0, len(candidates))
	for _, c := range candidates {
		if c.Available && core.PingFresh(c.LastSeen, now, e.cfg.StaleAfter) {
			fresh = append(fresh, c)
		}
	}
	if len(fresh) == 0 {
		e.metrics.DispatchAttempts.WithLabelValues("no_candidates").Inc()
		if len(candidates) > 0 {
			e.metrics.GeoMatchRequests.WithLabelValues("all_stale").Inc()
		}
		return order, nil
	}

	demand, err := e.repo.CountOrdersNear(ctx, order.TenantID, order.Pickup, e.cfg.RadiusMeters,
		[]core.OrderStatus{core.OrderCreated, core.OrderSearching})
	if err != nil {
		return order, err
	}
	supply := len(fresh)

	locked := 0
	for _, candidate := range fresh {
		release, acquired, err := e.locker.Acquire(ctx, core.DriverLockKey(order.TenantID, candidate.DriverID), e.cfg.LockTTL)
		if err != nil {
			return order, fmt.Errorf("acquire driver lock: %w", err)
		}
		if !acquired {
			locked++
			continue
		}

		// Re-check freshness after any queueing on the lock.
		if !core.PingFresh(candidate.LastSeen, e.clock.Now(), e.cfg.StaleAfter) {
			_ = release(ctx)
			continue
		}

		quote := core.BuildQuote(candidate.DriverID, candidate.Point, candidate.SpeedMPS,
			order, demand, supply, e.cfg.BaseFareCents, e.cfg.PerKMCents, e.cfg.PerMinuteCents)
		assigned, ok, err := e.repo.AssignOrder(ctx, order.TenantID, order.ID, candidate.DriverID, quote)
		_ = release(ctx)
		if err != nil {
			return order, err
		}
		if !ok {
			// Either the order was claimed/cancelled concurrently or the driver
			// became busy. Re-read and stop if the order is no longer SEARCHING.
			current, getErr := e.repo.GetOrder(ctx, order.TenantID, order.ID)
			if getErr == nil && current.Status != core.OrderSearching {
				return current, nil
			}
			continue
		}

		if err := e.geo.SetAvailable(ctx, order.TenantID, candidate.DriverID, false); err != nil {
			e.logger.WarnContext(ctx, "mark driver unavailable in geo index failed", "driver_id", candidate.DriverID, "err", err)
		}
		e.metrics.DispatchAttempts.WithLabelValues("assigned").Inc()
		e.incrUsage(ctx, order.TenantID, core.UsageDispatches, 1)
		e.publish(ctx, assigned, core.EventOrderAssigned, map[string]any{
			"status":             string(core.OrderAssigned),
			"driver_id":          candidate.DriverID,
			"eta_seconds":        quote.ETASeconds,
			"surge_multiplier":   quote.SurgeMultiplier,
			"fare_cents":         quote.FareCents,
			"driver_distance_m":  quote.DriverDistanceMeters,
			"assigned_driver_id": candidate.DriverID,
		})
		e.logger.InfoContext(ctx, "order assigned",
			"tenant_id", order.TenantID, "order_id", order.ID,
			"driver_id", candidate.DriverID, "eta_seconds", quote.ETASeconds,
			"surge", quote.SurgeMultiplier, "attempts", attempts)
		return assigned, nil
	}

	if locked > 0 && locked == len(fresh) {
		e.metrics.DispatchAttempts.WithLabelValues("contended").Inc()
	} else {
		e.metrics.DispatchAttempts.WithLabelValues("no_assignment").Inc()
	}
	return order, nil
}

// Transition advances an order with CAS semantics and publishes the change.
func (e *Engine) Transition(ctx context.Context, tenantID, orderID string, to core.OrderStatus, reason string, actor core.Actor) (core.Order, error) {
	current, err := e.repo.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		return core.Order{}, err
	}
	if err := core.ValidateTransition(current.Status, to); err != nil {
		return current, err
	}
	if to == core.OrderCancelled && reason == "" {
		reason = "cancelled by " + string(actor.Role)
	}

	updated, ok, err := e.repo.TransitionOrder(ctx, tenantID, orderID, current.Status, to, actor, reason)
	if err != nil {
		return core.Order{}, err
	}
	if !ok {
		// Lost the CAS: someone else advanced it. Re-read for a useful error.
		latest, getErr := e.repo.GetOrder(ctx, tenantID, orderID)
		if getErr == nil {
			return latest, fmt.Errorf("%w: order is %s, expected %s", core.ErrConflict, latest.Status, current.Status)
		}
		return core.Order{}, fmt.Errorf("%w: concurrent update", core.ErrConflict)
	}

	e.metrics.OrderTransitions.WithLabelValues(string(current.Status), string(to)).Inc()
	e.publish(ctx, updated, core.EventOrderUpdated, map[string]any{
		"status":             string(updated.Status),
		"assigned_driver_id": deref(updated.AssignedDriverID),
		"surge_multiplier":   updated.SurgeMultiplier,
		"eta_seconds":        updated.ETASeconds,
		"reason":             reason,
	})
	if to == core.OrderCompleted {
		e.incrUsage(ctx, tenantID, core.UsageOrdersCompleted, 1)
	}
	if to == core.OrderCompleted || to == core.OrderCancelled {
		e.refreshDriverAvailability(ctx, tenantID, updated)
	}
	e.logger.InfoContext(ctx, "order transitioned",
		"tenant_id", tenantID, "order_id", orderID,
		"from", current.Status, "to", to, "actor_role", actor.Role, "actor_id", actor.ID)
	return updated, nil
}

// refreshDriverAvailability puts a released driver back into the geo index so
// they can receive new orders without waiting for the next GPS ping.
func (e *Engine) refreshDriverAvailability(ctx context.Context, tenantID string, order core.Order) {
	if order.AssignedDriverID == nil {
		return
	}
	driver, err := e.repo.GetDriver(ctx, tenantID, *order.AssignedDriverID)
	if err != nil || driver.Status != core.DriverAvailable {
		return
	}
	if err := e.geo.SetAvailable(ctx, tenantID, driver.ID, true); err != nil {
		e.logger.WarnContext(ctx, "refresh driver availability failed", "driver_id", driver.ID, "err", err)
	}
}

func (e *Engine) publish(ctx context.Context, order core.Order, eventType string, payload map[string]any) {
	payload["order_id"] = order.ID
	ev := core.Event{
		ID:         uuid.NewString(),
		Type:       eventType,
		TenantID:   order.TenantID,
		OrderID:    order.ID,
		Payload:    payload,
		OccurredAt: e.clock.Now(),
	}
	if e.broker != nil {
		if err := e.broker.Publish(ctx, order.TenantID, ev); err != nil {
			e.logger.WarnContext(ctx, "publish live event failed", "type", eventType, "err", err)
		}
	}
	if e.queue != nil {
		if err := e.queue.Enqueue(ctx, ev); err != nil {
			e.logger.WarnContext(ctx, "enqueue async event failed", "type", eventType, "err", err)
		}
	}
}

func (e *Engine) incrUsage(ctx context.Context, tenantID string, metric core.UsageMetric, delta int64) {
	if e.meter == nil {
		return
	}
	if err := e.meter.Incr(ctx, tenantID, metric, delta); err != nil {
		e.logger.WarnContext(ctx, "usage increment failed", "metric", metric, "err", err)
		return
	}
	e.metrics.UsageEvents.WithLabelValues(string(metric)).Add(float64(delta))
}

func sameRequest(o core.Order, in CreateOrderInput) bool {
	return o.CustomerName == in.CustomerName &&
		o.ExternalRef == in.ExternalRef &&
		samePoint(o.Pickup, in.Pickup) && samePoint(o.Dropoff, in.Dropoff)
}

func samePoint(a, b core.Point) bool {
	return math.Abs(a.Lat-b.Lat) < 1e-6 && math.Abs(a.Lng-b.Lng) < 1e-6
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// IsRetryable reports whether a matching error should be retried by the worker.
func IsRetryable(err error) bool {
	return !errors.Is(err, core.ErrConflict) && !errors.Is(err, core.ErrValidation)
}
