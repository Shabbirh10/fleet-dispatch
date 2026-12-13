// Package fakes contains in-memory implementations of the core ports, used by
// unit and HTTP tests and by the optional local demo mode. They mimic the
// tenant isolation and atomicity guarantees of the production adapters.
package fakes

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// Clock is a controllable clock.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock returns a clock pinned to t.
func NewClock(t time.Time) *Clock { return &Clock{now: t} }

// Now implements core.Clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Set pins the clock to t.
func (c *Clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// Repo is an in-memory core.Repository.
type Repo struct {
	mu    sync.RWMutex
	clock core.Clock

	tenants       map[string]core.Tenant
	apiKeys       map[string]core.APIKey
	hashToID      map[string]string
	drivers       map[string]map[string]core.Driver
	orders        map[string]map[string]core.Order
	events        map[string][]core.OrderEvent // key tenant|order
	usage         map[string]map[string]map[string]int64
	webhooks      map[string][]core.WebhookEndpoint
	routes        map[string]map[string][]core.RoutePoint // tenant -> driver -> points
	notifications []core.NotificationRecord
}

// NewRepo builds an empty in-memory repository.
func NewRepo(clock core.Clock) *Repo {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &Repo{
		clock:    clock,
		tenants:  map[string]core.Tenant{},
		apiKeys:  map[string]core.APIKey{},
		hashToID: map[string]string{},
		drivers:  map[string]map[string]core.Driver{},
		orders:   map[string]map[string]core.Order{},
		events:   map[string][]core.OrderEvent{},
		usage:    map[string]map[string]map[string]int64{},
		webhooks: map[string][]core.WebhookEndpoint{},
		routes:   map[string]map[string][]core.RoutePoint{},
	}
}

func key(parts ...string) string { return strings.Join(parts, "|") }

func (r *Repo) tenantLocked(tenantID string) (core.Tenant, error) {
	t, ok := r.tenants[tenantID]
	if !ok {
		return core.Tenant{}, core.ErrNotFound
	}
	return t, nil
}

// CreateTenant implements core.Repository.
func (r *Repo) CreateTenant(_ context.Context, t core.Tenant) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.tenants {
		if existing.Slug == t.Slug {
			return fmt.Errorf("%w: slug already exists", core.ErrConflict)
		}
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = r.clock.Now()
	}
	r.tenants[t.ID] = t
	r.drivers[t.ID] = map[string]core.Driver{}
	r.orders[t.ID] = map[string]core.Order{}
	return nil
}

// SetTenantStatus mutates tenant status for tests.
func (r *Repo) SetTenantStatus(tenantID, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.tenants[tenantID]
	if !ok {
		return core.ErrNotFound
	}
	t.Status = status
	r.tenants[tenantID] = t
	return nil
}

// GetTenant implements core.Repository.
func (r *Repo) GetTenant(_ context.Context, tenantID string) (core.Tenant, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tenantLocked(tenantID)
}

// ListTenantIDs implements core.Repository.
func (r *Repo) ListTenantIDs(context.Context) ([]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.tenants))
	for id := range r.tenants {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// CreateAPIKey implements core.Repository.
func (r *Repo) CreateAPIKey(_ context.Context, k core.APIKey) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.tenantLocked(k.TenantID); err != nil {
		return err
	}
	if _, exists := r.hashToID[hex.EncodeToString(k.Hash)]; exists {
		return fmt.Errorf("%w: key hash exists", core.ErrConflict)
	}
	if k.CreatedAt.IsZero() {
		k.CreatedAt = r.clock.Now()
	}
	r.apiKeys[k.ID] = k
	r.hashToID[hex.EncodeToString(k.Hash)] = k.ID
	return nil
}

// LookupAPIKey implements core.Repository.
func (r *Repo) LookupAPIKey(_ context.Context, hash []byte) (core.APIKey, core.Tenant, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.hashToID[hex.EncodeToString(hash)]
	if !ok {
		return core.APIKey{}, core.Tenant{}, core.ErrNotFound
	}
	k := r.apiKeys[id]
	t, err := r.tenantLocked(k.TenantID)
	if err != nil {
		return core.APIKey{}, core.Tenant{}, err
	}
	return k, t, nil
}

// ListAPIKeys implements core.Repository.
func (r *Repo) ListAPIKeys(_ context.Context, tenantID string) ([]core.APIKey, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []core.APIKey{}
	for _, k := range r.apiKeys {
		if k.TenantID == tenantID {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// RevokeAPIKey implements core.Repository.
func (r *Repo) RevokeAPIKey(_ context.Context, tenantID, keyID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.apiKeys[keyID]
	if !ok || k.TenantID != tenantID {
		return false, nil
	}
	now := r.clock.Now()
	k.RevokedAt = &now
	r.apiKeys[keyID] = k
	return true, nil
}

// TouchAPIKey implements core.Repository.
func (r *Repo) TouchAPIKey(_ context.Context, keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.apiKeys[keyID]
	if !ok {
		return core.ErrNotFound
	}
	now := r.clock.Now()
	k.LastUsedAt = &now
	r.apiKeys[keyID] = k
	return nil
}

// CreateDriver implements core.Repository.
func (r *Repo) CreateDriver(_ context.Context, d core.Driver) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.tenantLocked(d.TenantID); err != nil {
		return err
	}
	if r.drivers[d.TenantID] == nil {
		r.drivers[d.TenantID] = map[string]core.Driver{}
	}
	for _, existing := range r.drivers[d.TenantID] {
		if existing.Phone == d.Phone {
			return fmt.Errorf("%w: phone already registered", core.ErrConflict)
		}
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = r.clock.Now()
	}
	d.UpdatedAt = r.clock.Now()
	r.drivers[d.TenantID][d.ID] = d
	return nil
}

// GetDriver implements core.Repository.
func (r *Repo) GetDriver(_ context.Context, tenantID, driverID string) (core.Driver, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.drivers[tenantID][driverID]
	if !ok {
		return core.Driver{}, core.ErrNotFound
	}
	return d, nil
}

// ListDrivers implements core.Repository.
func (r *Repo) ListDrivers(_ context.Context, tenantID string, status core.DriverStatus) ([]core.Driver, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []core.Driver{}
	for _, d := range r.drivers[tenantID] {
		if status == "" || d.Status == status {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// UpsertDriverLocation implements core.Repository.
func (r *Repo) UpsertDriverLocation(_ context.Context, tenantID, driverID string, ping core.LocationPing) (core.Driver, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.drivers[tenantID][driverID]
	if !ok {
		return core.Driver{}, core.ErrNotFound
	}
	lat, lng, heading, speed := ping.Lat, ping.Lng, ping.Heading, ping.SpeedMPS
	ts := ping.Timestamp.UTC()
	d.LastLat, d.LastLng, d.LastHeading, d.LastSpeedMPS = &lat, &lng, &heading, &speed
	d.LastPingAt = &ts
	if d.Status == core.DriverOffline {
		d.Status = core.DriverAvailable
	}
	d.UpdatedAt = r.clock.Now()
	r.drivers[tenantID][driverID] = d
	if r.routes[tenantID] == nil {
		r.routes[tenantID] = map[string][]core.RoutePoint{}
	}
	r.routes[tenantID][driverID] = append(r.routes[tenantID][driverID], core.RoutePoint{
		Lat: lat, Lng: lng, Heading: heading, SpeedMPS: speed, Timestamp: ts,
	})
	return d, nil
}

// MarkDriverOffline implements core.Repository.
func (r *Repo) MarkDriverOffline(_ context.Context, tenantID, driverID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.drivers[tenantID][driverID]
	if !ok {
		return core.ErrNotFound
	}
	d.Status = core.DriverOffline
	d.UpdatedAt = r.clock.Now()
	r.drivers[tenantID][driverID] = d
	return nil
}

// ReleaseDriver implements core.Repository.
func (r *Repo) ReleaseDriver(_ context.Context, tenantID, driverID string, staleBefore time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.drivers[tenantID][driverID]
	if !ok {
		return core.ErrNotFound
	}
	if d.Status == core.DriverBusy {
		if d.LastPingAt != nil && d.LastPingAt.Before(staleBefore) {
			d.Status = core.DriverOffline
		} else {
			d.Status = core.DriverAvailable
		}
		d.UpdatedAt = r.clock.Now()
		r.drivers[tenantID][driverID] = d
	}
	return nil
}

// CountDriversByStatus implements core.Repository.
func (r *Repo) CountDriversByStatus(_ context.Context, tenantID string) (map[core.DriverStatus]int64, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[core.DriverStatus]int64{}
	for _, d := range r.drivers[tenantID] {
		out[d.Status]++
	}
	return out, nil
}

// CreateOrder implements core.Repository.
func (r *Repo) CreateOrder(_ context.Context, o core.Order) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.tenantLocked(o.TenantID); err != nil {
		return err
	}
	if r.orders[o.TenantID] == nil {
		r.orders[o.TenantID] = map[string]core.Order{}
	}
	if o.IdempotencyKey != "" {
		for _, existing := range r.orders[o.TenantID] {
			if existing.IdempotencyKey == o.IdempotencyKey {
				return fmt.Errorf("%w: idempotency key exists", core.ErrConflict)
			}
		}
	}
	if o.CreatedAt.IsZero() {
		o.CreatedAt = r.clock.Now()
	}
	o.UpdatedAt = r.clock.Now()
	r.orders[o.TenantID][o.ID] = o
	return nil
}

// GetOrder implements core.Repository.
func (r *Repo) GetOrder(_ context.Context, tenantID, orderID string) (core.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.orders[tenantID][orderID]
	if !ok {
		return core.Order{}, core.ErrNotFound
	}
	return o, nil
}

// FindOrderByIdempotencyKey implements core.Repository.
func (r *Repo) FindOrderByIdempotencyKey(_ context.Context, tenantID, idem string) (core.Order, bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if idem == "" {
		return core.Order{}, false, nil
	}
	for _, o := range r.orders[tenantID] {
		if o.IdempotencyKey == idem {
			return o, true, nil
		}
	}
	return core.Order{}, false, nil
}

// ListOrders implements core.Repository.
func (r *Repo) ListOrders(_ context.Context, tenantID string, f core.OrderFilter) ([]core.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []core.Order{}
	for _, o := range r.orders[tenantID] {
		if f.Status != "" && o.Status != f.Status {
			continue
		}
		if f.DriverID != "" && (o.AssignedDriverID == nil || *o.AssignedDriverID != f.DriverID) {
			continue
		}
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if f.Offset > 0 && f.Offset < len(out) {
		out = out[f.Offset:]
	}
	if f.Limit > 0 && f.Limit < len(out) {
		out = out[:f.Limit]
	}
	return out, nil
}

// ListSearchingOrders implements core.Repository.
func (r *Repo) ListSearchingOrders(_ context.Context, tenantID string, maxAttempts, limit int) ([]core.Order, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []core.Order{}
	for _, o := range r.orders[tenantID] {
		if o.Status == core.OrderSearching && o.DispatchAttempts < maxAttempts {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}

// IncrementDispatchAttempts implements core.Repository.
func (r *Repo) IncrementDispatchAttempts(_ context.Context, tenantID, orderID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[tenantID][orderID]
	if !ok {
		return 0, core.ErrNotFound
	}
	o.DispatchAttempts++
	o.UpdatedAt = r.clock.Now()
	r.orders[tenantID][orderID] = o
	return o.DispatchAttempts, nil
}

// AssignOrder implements the atomic driver+order claim for tests.
func (r *Repo) AssignOrder(_ context.Context, tenantID, orderID, driverID string, q core.DispatchQuote) (core.Order, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[tenantID][orderID]
	if !ok {
		return core.Order{}, false, core.ErrNotFound
	}
	if o.Status != core.OrderSearching {
		return o, false, nil
	}
	d, ok := r.drivers[tenantID][driverID]
	if !ok {
		return o, false, core.ErrNotFound
	}
	if d.Status != core.DriverAvailable {
		return o, false, nil
	}
	now := r.clock.Now()
	d.Status = core.DriverBusy
	d.UpdatedAt = now
	r.drivers[tenantID][driverID] = d
	o.Status = core.OrderAssigned
	o.AssignedDriverID = &driverID
	o.DistanceMeters = q.TripDistanceMeters
	o.ETASeconds = q.ETASeconds
	o.SurgeMultiplier = q.SurgeMultiplier
	o.FareCents = q.FareCents
	o.AssignedAt = &now
	o.UpdatedAt = now
	o.Version++
	r.orders[tenantID][orderID] = o
	r.events[key(tenantID, orderID)] = append(r.events[key(tenantID, orderID)], core.OrderEvent{
		ID: uuid.NewString(), TenantID: tenantID, OrderID: orderID,
		FromStatus: statusPtr(core.OrderSearching), ToStatus: core.OrderAssigned,
		ActorRole: core.RoleDispatcher, ActorID: "dispatcher", CreatedAt: now,
	})
	return o, true, nil
}

// TransitionOrder implements the CAS transition + audit insert for tests.
func (r *Repo) TransitionOrder(_ context.Context, tenantID, orderID string, from, to core.OrderStatus, actor core.Actor, reason string) (core.Order, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[tenantID][orderID]
	if !ok {
		return core.Order{}, false, core.ErrNotFound
	}
	if o.Status != from {
		return o, false, nil
	}
	if err := core.ValidateTransition(from, to); err != nil {
		return o, false, err
	}
	now := r.clock.Now()
	o.Status = to
	o.UpdatedAt = now
	o.Version++
	switch to {
	case core.OrderPickedUp:
		o.PickedUpAt = &now
	case core.OrderCompleted:
		o.CompletedAt = &now
	case core.OrderCancelled:
		o.CancelledAt = &now
		o.CancelReason = reason
	}
	if (to == core.OrderCompleted || to == core.OrderCancelled) && o.AssignedDriverID != nil {
		if d, ok := r.drivers[tenantID][*o.AssignedDriverID]; ok {
			if d.LastPingAt != nil && d.LastPingAt.Before(now.Add(-90*time.Second)) {
				d.Status = core.DriverOffline
			} else {
				d.Status = core.DriverAvailable
			}
			d.UpdatedAt = now
			r.drivers[tenantID][d.ID] = d
		}
	}
	r.orders[tenantID][orderID] = o
	r.events[key(tenantID, orderID)] = append(r.events[key(tenantID, orderID)], core.OrderEvent{
		ID: uuid.NewString(), TenantID: tenantID, OrderID: orderID,
		FromStatus: statusPtr(from), ToStatus: to, ActorRole: actor.Role, ActorID: actor.ID,
		Metadata: map[string]any{"reason": reason}, CreatedAt: now,
	})
	return o, true, nil
}

// ListOrderEvents implements core.Repository.
func (r *Repo) ListOrderEvents(_ context.Context, tenantID, orderID string) ([]core.OrderEvent, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]core.OrderEvent(nil), r.events[key(tenantID, orderID)]...), nil
}

// ListRoute implements core.Repository.
func (r *Repo) ListRoute(_ context.Context, tenantID, orderID string) ([]core.RoutePoint, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	o, ok := r.orders[tenantID][orderID]
	if !ok {
		return nil, core.ErrNotFound
	}
	if o.AssignedDriverID == nil {
		return []core.RoutePoint{}, nil
	}
	return append([]core.RoutePoint(nil), r.routes[tenantID][*o.AssignedDriverID]...), nil
}

// CountOrdersNear implements core.Repository.
func (r *Repo) CountOrdersNear(_ context.Context, tenantID string, p core.Point, radiusMeters float64, statuses []core.OrderStatus) (int, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	allowed := map[core.OrderStatus]bool{}
	for _, s := range statuses {
		allowed[s] = true
	}
	count := 0
	for _, o := range r.orders[tenantID] {
		if len(allowed) > 0 && !allowed[o.Status] {
			continue
		}
		if core.HaversineMeters(p, o.Pickup) <= radiusMeters {
			count++
		}
	}
	return count, nil
}

// UpsertUsage implements core.Repository.
func (r *Repo) UpsertUsage(_ context.Context, tenantID, day string, metrics map[string]int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.usage[tenantID] == nil {
		r.usage[tenantID] = map[string]map[string]int64{}
	}
	if r.usage[tenantID][day] == nil {
		r.usage[tenantID][day] = map[string]int64{}
	}
	for k, v := range metrics {
		if v > r.usage[tenantID][day][k] {
			r.usage[tenantID][day][k] = v
		}
	}
	return nil
}

// GetUsage implements core.Repository.
func (r *Repo) GetUsage(_ context.Context, tenantID, day string) (map[string]int64, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]int64{}
	for k, v := range r.usage[tenantID][day] {
		out[k] = v
	}
	return out, nil
}

// CreateWebhook implements core.Repository.
func (r *Repo) CreateWebhook(_ context.Context, w core.WebhookEndpoint) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.tenantLocked(w.TenantID); err != nil {
		return err
	}
	r.webhooks[w.TenantID] = append(r.webhooks[w.TenantID], w)
	return nil
}

// ListWebhooks implements core.Repository.
func (r *Repo) ListWebhooks(_ context.Context, tenantID string) ([]core.WebhookEndpoint, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]core.WebhookEndpoint(nil), r.webhooks[tenantID]...), nil
}

// ListActiveWebhooks implements core.Repository.
func (r *Repo) ListActiveWebhooks(_ context.Context, tenantID, eventType string) ([]core.WebhookEndpoint, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := []core.WebhookEndpoint{}
	for _, w := range r.webhooks[tenantID] {
		if !w.Active {
			continue
		}
		if len(w.Events) == 0 || contains(w.Events, eventType) || contains(w.Events, "*") {
			out = append(out, w)
		}
	}
	return out, nil
}

// RecordNotification implements core.Repository.
func (r *Repo) RecordNotification(_ context.Context, n core.NotificationRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notifications = append(r.notifications, n)
	return nil
}

// Ping implements core.Repository.
func (r *Repo) Ping(context.Context) error { return nil }

// SchemaReady implements core.Repository.
func (r *Repo) SchemaReady(context.Context) error { return nil }

// Notifications exposes recorded notifications for assertions.
func (r *Repo) Notifications() []core.NotificationRecord {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]core.NotificationRecord(nil), r.notifications...)
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func statusPtr(s core.OrderStatus) *core.OrderStatus { return &s }

// Geo is an in-memory core.GeoIndex.
type Geo struct {
	mu      sync.RWMutex
	clock   core.Clock
	entries map[string]map[string]core.Candidate
}

// NewGeo builds an empty geo index. An optional clock makes staleness
// assertions deterministic.
func NewGeo(clock ...core.Clock) *Geo {
	var c core.Clock = core.SystemClock{}
	if len(clock) > 0 && clock[0] != nil {
		c = clock[0]
	}
	return &Geo{clock: c, entries: map[string]map[string]core.Candidate{}}
}

// Upsert implements core.GeoIndex.
func (g *Geo) Upsert(_ context.Context, tenantID, driverID string, p core.Point, heading, speedMPS float64, available bool, at time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.entries[tenantID] == nil {
		g.entries[tenantID] = map[string]core.Candidate{}
	}
	g.entries[tenantID][driverID] = core.Candidate{
		DriverID: driverID, Point: p, LastSeen: at.UTC(), Available: available,
		Heading: heading, SpeedMPS: speedMPS,
	}
	return nil
}

// SetAvailable implements core.GeoIndex.
func (g *Geo) SetAvailable(_ context.Context, tenantID, driverID string, available bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.entries[tenantID][driverID]; ok {
		c.Available = available
		g.entries[tenantID][driverID] = c
	}
	return nil
}

// Remove implements core.GeoIndex.
func (g *Geo) Remove(_ context.Context, tenantID, driverID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.entries[tenantID], driverID)
	return nil
}

// Nearby implements core.GeoIndex returning fresh and stale candidates alike;
// filtering staleness is the dispatch engine's job (mirrors the Redis adapter).
func (g *Geo) Nearby(_ context.Context, tenantID string, center core.Point, radiusMeters float64, limit int) ([]core.Candidate, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := []core.Candidate{}
	for _, c := range g.entries[tenantID] {
		c.DistanceMeters = core.HaversineMeters(center, c.Point)
		if c.DistanceMeters <= radiusMeters {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DistanceMeters < out[j].DistanceMeters })
	if limit > 0 && limit < len(out) {
		out = out[:limit]
	}
	return out, nil
}

// StaleDrivers implements core.GeoIndex.
func (g *Geo) StaleDrivers(_ context.Context, tenantID string, cutoff time.Time) ([]string, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := []string{}
	for id, c := range g.entries[tenantID] {
		if c.LastSeen.Before(cutoff) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ActiveCount implements core.GeoIndex.
func (g *Geo) ActiveCount(_ context.Context, tenantID string, staleAfter time.Duration) (int64, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	cutoff := g.clock.Now().Add(-staleAfter)
	var n int64
	for _, c := range g.entries[tenantID] {
		if c.LastSeen.After(cutoff) {
			n++
		}
	}
	return n, nil
}

// Health implements core.GeoIndex.
func (g *Geo) Health(context.Context) error { return nil }

// Locker is an in-memory core.Locker with token-checked release.
type Locker struct {
	mu    sync.Mutex
	locks map[string]lockEntry
}

type lockEntry struct {
	token   string
	expires time.Time
}

// NewLocker builds an empty locker.
func NewLocker() *Locker { return &Locker{locks: map[string]lockEntry{}} }

// Acquire implements core.Locker.
func (l *Locker) Acquire(_ context.Context, k string, ttl time.Duration) (core.ReleaseFunc, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if entry, ok := l.locks[k]; ok && entry.expires.After(now) {
		return nil, false, nil
	}
	token := uuid.NewString()
	l.locks[k] = lockEntry{token: token, expires: now.Add(ttl)}
	return func(context.Context) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		if entry, ok := l.locks[k]; ok && entry.token == token {
			delete(l.locks, k)
		}
		return nil
	}, true, nil
}

// Broker is an in-memory core.Broker.
type Broker struct {
	mu   sync.RWMutex
	subs map[string][]chan core.Event
}

// NewBroker builds an empty broker.
func NewBroker() *Broker { return &Broker{subs: map[string][]chan core.Event{}} }

// Publish implements core.Broker.
func (b *Broker) Publish(_ context.Context, tenantID string, ev core.Event) error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subs[tenantID] {
		select {
		case ch <- ev:
		default: // slow subscriber: drop instead of blocking the publisher
		}
	}
	return nil
}

// Subscribe implements core.Broker.
func (b *Broker) Subscribe(_ context.Context, tenantID string) (<-chan core.Event, func(), error) {
	ch := make(chan core.Event, 128)
	b.mu.Lock()
	b.subs[tenantID] = append(b.subs[tenantID], ch)
	b.mu.Unlock()
	cancel := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		list := b.subs[tenantID]
		for i := range list {
			if list[i] == ch {
				b.subs[tenantID] = append(list[:i], list[i+1:]...)
				close(ch)
				return
			}
		}
	}
	return ch, cancel, nil
}

// Queue is an in-memory core.TaskQueue.
type Queue struct {
	ch chan core.Event
}

// NewQueue builds a queue with the given buffer.
func NewQueue(size int) *Queue {
	if size <= 0 {
		size = 1024
	}
	return &Queue{ch: make(chan core.Event, size)}
}

// Enqueue implements core.TaskQueue.
func (q *Queue) Enqueue(_ context.Context, ev core.Event) error {
	select {
	case q.ch <- ev:
		return nil
	default:
		return errors.New("queue full")
	}
}

// Consume implements core.TaskQueue.
func (q *Queue) Consume(ctx context.Context, _, _ string, handler func(context.Context, core.Event) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev := <-q.ch:
			if err := handler(ctx, ev); err != nil {
				// At-least-once semantics: retry once inline, then continue.
				if err2 := handler(ctx, ev); err2 != nil {
					continue
				}
			}
		}
	}
}

// Meter is an in-memory core.Meter.
type Meter struct {
	mu    sync.Mutex
	clock core.Clock
	m     map[string]map[string]map[string]int64
}

// NewMeter builds an empty meter. The optional clock keeps day buckets
// deterministic in tests.
func NewMeter(clock ...core.Clock) *Meter {
	var c core.Clock = core.SystemClock{}
	if len(clock) > 0 && clock[0] != nil {
		c = clock[0]
	}
	return &Meter{clock: c, m: map[string]map[string]map[string]int64{}}
}

// Incr implements core.Meter.
func (m *Meter) Incr(_ context.Context, tenantID string, metric core.UsageMetric, delta int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	day := m.clock.Now().UTC().Format("2006-01-02")
	if m.m[tenantID] == nil {
		m.m[tenantID] = map[string]map[string]int64{}
	}
	if m.m[tenantID][day] == nil {
		m.m[tenantID][day] = map[string]int64{}
	}
	m.m[tenantID][day][string(metric)] += delta
	return nil
}

// Snapshot implements core.Meter.
func (m *Meter) Snapshot(_ context.Context, tenantID, day string) (map[string]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int64{}
	for k, v := range m.m[tenantID][day] {
		out[k] = v
	}
	return out, nil
}
