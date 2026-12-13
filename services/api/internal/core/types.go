// Package core contains the domain model, invariants and port (interface)
// definitions shared by every adapter. It must not import infrastructure
// packages.
package core

import (
	"time"
)

// Role is an RBAC role bound to an API key or JWT.
type Role string

const (
	RoleAdmin      Role = "admin"
	RoleDispatcher Role = "dispatcher"
	RoleDriver     Role = "driver"
	RoleViewer     Role = "viewer"
)

// Valid reports whether the role is part of the supported RBAC set.
func (r Role) Valid() bool {
	switch r {
	case RoleAdmin, RoleDispatcher, RoleDriver, RoleViewer:
		return true
	default:
		return false
	}
}

// CanDispatch returns true for roles allowed to create and advance orders.
func (r Role) CanDispatch() bool { return r == RoleAdmin || r == RoleDispatcher }

// CanManageTenant returns true for roles allowed to manage keys, drivers and webhooks.
func (r Role) CanManageTenant() bool { return r == RoleAdmin }

// Tenant is a fleet operator / organization. Every other aggregate is scoped by it.
type Tenant struct {
	ID              string    `json:"id"`
	Slug            string    `json:"slug"`
	Name            string    `json:"name"`
	Plan            string    `json:"plan"`
	RateLimitPerMin int       `json:"rate_limit_per_min"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
}

// TenantStatusActive is the only status that may authenticate.
const TenantStatusActive = "active"

// APIKey is a hashed, scoped credential. The plaintext key is never persisted.
type APIKey struct {
	ID         string     `json:"id"`
	TenantID   string     `json:"tenant_id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Hash       []byte     `json:"-"`
	Role       Role       `json:"role"`
	DriverID   *string    `json:"driver_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// Revoked reports whether the key can no longer be used.
func (k APIKey) Revoked() bool { return k.RevokedAt != nil }

// DriverStatus is the availability state of a driver.
type DriverStatus string

const (
	DriverAvailable DriverStatus = "available"
	DriverBusy      DriverStatus = "busy"
	DriverOffline   DriverStatus = "offline"
)

// Driver is a tenant-scoped vehicle operator.
type Driver struct {
	ID           string       `json:"id"`
	TenantID     string       `json:"tenant_id"`
	Name         string       `json:"name"`
	Phone        string       `json:"phone"`
	VehicleType  string       `json:"vehicle_type"`
	Status       DriverStatus `json:"status"`
	LastLat      *float64     `json:"last_lat,omitempty"`
	LastLng      *float64     `json:"last_lng,omitempty"`
	LastHeading  *float64     `json:"last_heading,omitempty"`
	LastSpeedMPS *float64     `json:"last_speed_mps,omitempty"`
	LastPingAt   *time.Time   `json:"last_ping_at,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`
}

// LocationPing is a GPS sample accepted from a driver.
type LocationPing struct {
	DriverID   string    `json:"driver_id"`
	Lat        float64   `json:"lat"`
	Lng        float64   `json:"lng"`
	Heading    float64   `json:"heading"`
	SpeedMPS   float64   `json:"speed"`
	Timestamp  time.Time `json:"timestamp"`
	ReceivedAt time.Time `json:"received_at"`
}

// OrderStatus is the lifecycle state of a dispatch order.
type OrderStatus string

const (
	OrderCreated   OrderStatus = "CREATED"
	OrderSearching OrderStatus = "SEARCHING"
	OrderAssigned  OrderStatus = "ASSIGNED"
	OrderPickedUp  OrderStatus = "PICKED_UP"
	OrderInTransit OrderStatus = "IN_TRANSIT"
	OrderCompleted OrderStatus = "COMPLETED"
	OrderCancelled OrderStatus = "CANCELLED"
)

// Point is a WGS84 coordinate.
type Point struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// Order is a dispatch request and its durable state.
type Order struct {
	ID               string      `json:"id"`
	TenantID         string      `json:"tenant_id"`
	ExternalRef      string      `json:"external_ref,omitempty"`
	CustomerName     string      `json:"customer_name"`
	CustomerPhone    string      `json:"customer_phone,omitempty"`
	Status           OrderStatus `json:"status"`
	Pickup           Point       `json:"pickup"`
	Dropoff          Point       `json:"dropoff"`
	PickupAddress    string      `json:"pickup_address,omitempty"`
	DropoffAddress   string      `json:"dropoff_address,omitempty"`
	DistanceMeters   int         `json:"distance_meters"`
	ETASeconds       int         `json:"eta_seconds"`
	SurgeMultiplier  float64     `json:"surge_multiplier"`
	FareCents        int64       `json:"fare_cents"`
	AssignedDriverID *string     `json:"assigned_driver_id,omitempty"`
	IdempotencyKey   string      `json:"-"`
	DispatchAttempts int         `json:"dispatch_attempts"`
	Version          int         `json:"version"`
	CancelReason     string      `json:"cancel_reason,omitempty"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
	AssignedAt       *time.Time  `json:"assigned_at,omitempty"`
	PickedUpAt       *time.Time  `json:"picked_up_at,omitempty"`
	CompletedAt      *time.Time  `json:"completed_at,omitempty"`
	CancelledAt      *time.Time  `json:"cancelled_at,omitempty"`
}

// DispatchQuote is the deterministic outcome of a matching attempt.
type DispatchQuote struct {
	DriverID             string  `json:"driver_id"`
	DriverDistanceMeters float64 `json:"driver_distance_meters"`
	TripDistanceMeters   int     `json:"trip_distance_meters"`
	ETASeconds           int     `json:"eta_seconds"`
	SurgeMultiplier      float64 `json:"surge_multiplier"`
	FareCents            int64   `json:"fare_cents"`
}

// Actor identifies who performed a state transition.
type Actor struct {
	Role     Role   `json:"role"`
	ID       string `json:"id"`
	DriverID string `json:"driver_id,omitempty"`
}

// OrderEvent is an immutable audit record for a transition.
type OrderEvent struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenant_id"`
	OrderID    string         `json:"order_id"`
	FromStatus *OrderStatus   `json:"from_status,omitempty"`
	ToStatus   OrderStatus    `json:"to_status"`
	ActorRole  Role           `json:"actor_role"`
	ActorID    string         `json:"actor_id"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

// RoutePoint is a historical GPS sample associated with a driver.
type RoutePoint struct {
	Lat       float64   `json:"lat"`
	Lng       float64   `json:"lng"`
	Heading   float64   `json:"heading"`
	SpeedMPS  float64   `json:"speed"`
	Timestamp time.Time `json:"timestamp"`
}

// OrderFilter narrows order listings.
type OrderFilter struct {
	Status   OrderStatus
	DriverID string
	Limit    int
	Offset   int
}

// WebhookEndpoint is a tenant-scoped notification target.
type WebhookEndpoint struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	URL       string    `json:"url"`
	Secret    string    `json:"-"`
	Events    []string  `json:"events"`
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
}

// NotificationRecord audits a webhook delivery attempt.
type NotificationRecord struct {
	ID         string    `json:"id"`
	TenantID   string    `json:"tenant_id"`
	EndpointID string    `json:"endpoint_id"`
	EventType  string    `json:"event_type"`
	Status     string    `json:"status"`
	Attempts   int       `json:"attempts"`
	LastError  string    `json:"last_error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// Event is the transport envelope for live (Pub/Sub) and async (Streams) events.
type Event struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	TenantID   string         `json:"tenant_id"`
	OrderID    string         `json:"order_id,omitempty"`
	DriverID   string         `json:"driver_id,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
	OccurredAt time.Time      `json:"occurred_at"`
}

// Event types.
const (
	EventDriverLocation = "driver.location"
	EventDriverOffline  = "driver.offline"
	EventOrderCreated   = "order.created"
	EventOrderAssigned  = "order.assigned"
	EventOrderUpdated   = "order.updated"
)

// UsageMetric names billable meters.
type UsageMetric string

const (
	UsageDispatches      UsageMetric = "dispatches_count"
	UsageLocationPings   UsageMetric = "location_pings_count"
	UsageOrdersCreated   UsageMetric = "orders_created"
	UsageOrdersCompleted UsageMetric = "orders_completed"
)

// UsageSummary is returned by GET /v1/usage.
type UsageSummary struct {
	TenantID       string           `json:"tenant_id"`
	Day            string           `json:"day"`
	Metrics        map[string]int64 `json:"metrics"`
	ActiveDrivers  int64            `json:"active_drivers"`
	Pricing        UsagePricing     `json:"pricing"`
	EstimatedCents int64            `json:"estimated_cents"`
}

// UsagePricing documents the configured plan rates used for estimates.
type UsagePricing struct {
	BaseFareCents    int64 `json:"base_fare_cents"`
	PerKMCents       int64 `json:"per_km_cents"`
	PerMinCents      int64 `json:"per_min_cents"`
	PerDispatchCents int64 `json:"per_dispatch_cents"`
	PerPingCents     int64 `json:"per_ping_cents"`
}

// Keyspace helpers keep Redis tenant isolation in one place.
func TenantPrefix(tenantID string) string { return "t:" + tenantID + ":" }
func GeoKey(tenantID string) string       { return TenantPrefix(tenantID) + "geo:drivers" }
func HeartbeatKey(tenantID string) string { return TenantPrefix(tenantID) + "hb:drivers" }
func DriverStateKey(tenantID, driverID string) string {
	return TenantPrefix(tenantID) + "driver:" + driverID + ":state"
}
func DriverLockKey(tenantID, driverID string) string {
	return TenantPrefix(tenantID) + "lock:driver:" + driverID
}
func RateLimitKey(tenantID string, window int64) string {
	return TenantPrefix(tenantID) + "rl:" + itoa(window)
}
func UsageKey(tenantID, day string) string { return TenantPrefix(tenantID) + "usage:" + day }
func LiveChannel(tenantID string) string   { return TenantPrefix(tenantID) + "live" }
func StreamKey(tenantID string) string     { return TenantPrefix(tenantID) + "stream:events" }

func itoa(v int64) string {
	// small, allocation-light helper for cache keys; strconv is fine too.
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
