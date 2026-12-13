package core

import (
	"context"
	"time"
)

// Repository is the durable system of record. Every method that touches
// tenant-owned data takes tenantID explicitly; the Postgres adapter additionally
// enforces it with row-level security.
type Repository interface {
	// Platform / identity.
	CreateTenant(ctx context.Context, t Tenant) error
	GetTenant(ctx context.Context, tenantID string) (Tenant, error)
	ListTenantIDs(ctx context.Context) ([]string, error)

	CreateAPIKey(ctx context.Context, k APIKey) error
	LookupAPIKey(ctx context.Context, hash []byte) (APIKey, Tenant, error)
	ListAPIKeys(ctx context.Context, tenantID string) ([]APIKey, error)
	RevokeAPIKey(ctx context.Context, tenantID, keyID string) (bool, error)
	TouchAPIKey(ctx context.Context, keyID string) error

	// Drivers.
	CreateDriver(ctx context.Context, d Driver) error
	GetDriver(ctx context.Context, tenantID, driverID string) (Driver, error)
	ListDrivers(ctx context.Context, tenantID string, status DriverStatus) ([]Driver, error)
	UpsertDriverLocation(ctx context.Context, tenantID, driverID string, ping LocationPing) (Driver, error)
	MarkDriverOffline(ctx context.Context, tenantID, driverID string) error
	ReleaseDriver(ctx context.Context, tenantID, driverID string, staleBefore time.Time) error
	CountDriversByStatus(ctx context.Context, tenantID string) (map[DriverStatus]int64, error)

	// Orders.
	CreateOrder(ctx context.Context, o Order) error
	GetOrder(ctx context.Context, tenantID, orderID string) (Order, error)
	FindOrderByIdempotencyKey(ctx context.Context, tenantID, key string) (Order, bool, error)
	ListOrders(ctx context.Context, tenantID string, f OrderFilter) ([]Order, error)
	ListSearchingOrders(ctx context.Context, tenantID string, maxAttempts, limit int) ([]Order, error)
	IncrementDispatchAttempts(ctx context.Context, tenantID, orderID string) (int, error)
	AssignOrder(ctx context.Context, tenantID, orderID, driverID string, q DispatchQuote) (Order, bool, error)
	TransitionOrder(ctx context.Context, tenantID, orderID string, from, to OrderStatus, actor Actor, reason string) (Order, bool, error)
	ListOrderEvents(ctx context.Context, tenantID, orderID string) ([]OrderEvent, error)
	ListRoute(ctx context.Context, tenantID, orderID string) ([]RoutePoint, error)
	CountOrdersNear(ctx context.Context, tenantID string, p Point, radiusMeters float64, statuses []OrderStatus) (int, error)

	// Usage aggregates (flushed from Redis counters by the worker).
	UpsertUsage(ctx context.Context, tenantID, day string, metrics map[string]int64) error
	GetUsage(ctx context.Context, tenantID, day string) (map[string]int64, error)

	// Webhook notification targets + audit.
	CreateWebhook(ctx context.Context, w WebhookEndpoint) error
	ListWebhooks(ctx context.Context, tenantID string) ([]WebhookEndpoint, error)
	ListActiveWebhooks(ctx context.Context, tenantID, eventType string) ([]WebhookEndpoint, error)
	RecordNotification(ctx context.Context, n NotificationRecord) error

	// Health.
	Ping(ctx context.Context) error
	SchemaReady(ctx context.Context) error
}

// Candidate is a nearby driver projected by the geo index.
type Candidate struct {
	DriverID       string
	Point          Point
	DistanceMeters float64
	LastSeen       time.Time
	Available      bool
	Heading        float64
	SpeedMPS       float64
}

// GeoIndex is the low-latency, rebuildable spatial index.
type GeoIndex interface {
	Upsert(ctx context.Context, tenantID, driverID string, p Point, heading, speedMPS float64, available bool, at time.Time) error
	Remove(ctx context.Context, tenantID, driverID string) error
	Nearby(ctx context.Context, tenantID string, center Point, radiusMeters float64, limit int) ([]Candidate, error)
	SetAvailable(ctx context.Context, tenantID, driverID string, available bool) error
	StaleDrivers(ctx context.Context, tenantID string, cutoff time.Time) ([]string, error)
	ActiveCount(ctx context.Context, tenantID string, staleAfter time.Duration) (int64, error)
	Health(ctx context.Context) error
}

// ReleaseFunc releases a distributed lock. It must be safe to call once.
type ReleaseFunc func(ctx context.Context) error

// Locker provides short-lived mutual exclusion, keyed by tenant-scoped strings.
type Locker interface {
	Acquire(ctx context.Context, key string, ttl time.Duration) (ReleaseFunc, bool, error)
}

// Broker fans live events out to WebSocket subscribers across API replicas.
type Broker interface {
	Publish(ctx context.Context, tenantID string, ev Event) error
	Subscribe(ctx context.Context, tenantID string) (<-chan Event, func(), error)
}

// TaskQueue is a durable at-least-once queue for async work (webhooks, usage).
type TaskQueue interface {
	Enqueue(ctx context.Context, ev Event) error
	Consume(ctx context.Context, group, consumer string, handler func(context.Context, Event) error) error
}

// Meter records billable usage counters.
type Meter interface {
	Incr(ctx context.Context, tenantID string, metric UsageMetric, delta int64) error
	Snapshot(ctx context.Context, tenantID, day string) (map[string]int64, error)
}

// Clock allows deterministic tests.
type Clock interface{ Now() time.Time }

// SystemClock is the production clock.
type SystemClock struct{}

// Now implements Clock.
func (SystemClock) Now() time.Time { return time.Now().UTC() }
