// Package service contains application services that coordinate repositories,
// auth and the dispatch engine for HTTP handlers and workers.
package service

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/auth"
	"github.com/waypoint/fleet-dispatch/services/api/internal/config"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

var slugPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// TenantService provisions tenants, API keys, drivers and webhooks.
type TenantService struct {
	repo   core.Repository
	clock  core.Clock
	cfg    config.Config
	logger *slog.Logger
}

// NewTenantService constructs the tenant service.
func NewTenantService(repo core.Repository, clock core.Clock, cfg config.Config, logger *slog.Logger) *TenantService {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &TenantService{repo: repo, clock: clock, cfg: cfg, logger: logger}
}

// CreateTenant provisions a tenant and its first admin API key.
func (s *TenantService) CreateTenant(ctx context.Context, slug, name, plan string, rateLimit int) (core.Tenant, string, core.APIKey, error) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if !slugPattern.MatchString(slug) {
		return core.Tenant{}, "", core.APIKey{}, fmt.Errorf("%w: slug must be lowercase alphanumeric with dashes", core.ErrValidation)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return core.Tenant{}, "", core.APIKey{}, fmt.Errorf("%w: name is required", core.ErrValidation)
	}
	if plan == "" {
		plan = "standard"
	}
	if rateLimit <= 0 {
		rateLimit = s.cfg.DefaultRateLimitPerMin
	}
	if rateLimit > 100000 {
		return core.Tenant{}, "", core.APIKey{}, fmt.Errorf("%w: rate_limit_per_min too large", core.ErrValidation)
	}

	tenant := core.Tenant{
		ID: uuid.NewString(), Slug: slug, Name: name, Plan: plan,
		RateLimitPerMin: rateLimit, Status: core.TenantStatusActive, CreatedAt: s.clock.Now(),
	}
	if err := s.repo.CreateTenant(ctx, tenant); err != nil {
		return core.Tenant{}, "", core.APIKey{}, err
	}
	plaintext, key, err := auth.GenerateAPIKey(tenant.ID, "bootstrap admin", core.RoleAdmin, nil, s.clock.Now())
	if err != nil {
		return tenant, "", core.APIKey{}, err
	}
	if err := s.repo.CreateAPIKey(ctx, key); err != nil {
		return tenant, "", core.APIKey{}, err
	}
	s.logger.InfoContext(ctx, "tenant provisioned", "tenant_id", tenant.ID, "slug", slug, "plan", plan)
	return tenant, plaintext, key, nil
}

// CreateAPIKey issues a scoped credential. The plaintext is returned once.
func (s *TenantService) CreateAPIKey(ctx context.Context, tenantID, name string, role core.Role, driverID string) (string, core.APIKey, error) {
	if !role.Valid() {
		return "", core.APIKey{}, fmt.Errorf("%w: unknown role", core.ErrValidation)
	}
	if name == "" {
		name = string(role) + " key"
	}
	var driverPtr *string
	if role == core.RoleDriver {
		if driverID == "" {
			return "", core.APIKey{}, fmt.Errorf("%w: driver role requires driver_id", core.ErrValidation)
		}
		if _, err := s.repo.GetDriver(ctx, tenantID, driverID); err != nil {
			return "", core.APIKey{}, err
		}
		driverPtr = &driverID
	} else if driverID != "" {
		return "", core.APIKey{}, fmt.Errorf("%w: driver_id only valid for driver role", core.ErrValidation)
	}

	plaintext, key, err := auth.GenerateAPIKey(tenantID, name, role, driverPtr, s.clock.Now())
	if err != nil {
		return "", core.APIKey{}, err
	}
	if err := s.repo.CreateAPIKey(ctx, key); err != nil {
		return "", core.APIKey{}, err
	}
	return plaintext, key, nil
}

// ListAPIKeys returns credential metadata without hashes.
func (s *TenantService) ListAPIKeys(ctx context.Context, tenantID string) ([]core.APIKey, error) {
	return s.repo.ListAPIKeys(ctx, tenantID)
}

// RevokeAPIKey revokes one key scoped to the tenant.
func (s *TenantService) RevokeAPIKey(ctx context.Context, tenantID, keyID string) error {
	ok, err := s.repo.RevokeAPIKey(ctx, tenantID, keyID)
	if err != nil {
		return err
	}
	if !ok {
		return core.ErrNotFound
	}
	return nil
}

// CreateDriver adds a driver to the tenant roster.
func (s *TenantService) CreateDriver(ctx context.Context, tenantID, name, phone, vehicleType string) (core.Driver, error) {
	name = strings.TrimSpace(name)
	phone = strings.TrimSpace(phone)
	if name == "" || phone == "" {
		return core.Driver{}, fmt.Errorf("%w: name and phone are required", core.ErrValidation)
	}
	if vehicleType == "" {
		vehicleType = "sedan"
	}
	now := s.clock.Now()
	driver := core.Driver{
		ID: uuid.NewString(), TenantID: tenantID, Name: name, Phone: phone,
		VehicleType: vehicleType, Status: core.DriverOffline, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.repo.CreateDriver(ctx, driver); err != nil {
		return core.Driver{}, err
	}
	return driver, nil
}

// ListDrivers lists the tenant roster.
func (s *TenantService) ListDrivers(ctx context.Context, tenantID string, status core.DriverStatus) ([]core.Driver, error) {
	if status != "" && status != core.DriverAvailable && status != core.DriverBusy && status != core.DriverOffline {
		return nil, fmt.Errorf("%w: invalid driver status", core.ErrValidation)
	}
	return s.repo.ListDrivers(ctx, tenantID, status)
}

// CreateWebhook registers a tenant notification target.
func (s *TenantService) CreateWebhook(ctx context.Context, tenantID, url string, events []string) (core.WebhookEndpoint, error) {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return core.WebhookEndpoint{}, fmt.Errorf("%w: url must be http(s)", core.ErrValidation)
	}
	secret, err := config.GenerateSecret(32)
	if err != nil {
		return core.WebhookEndpoint{}, err
	}
	w := core.WebhookEndpoint{
		ID: uuid.NewString(), TenantID: tenantID, URL: url, Secret: secret,
		Events: events, Active: true, CreatedAt: s.clock.Now(),
	}
	if err := s.repo.CreateWebhook(ctx, w); err != nil {
		return core.WebhookEndpoint{}, err
	}
	return w, nil
}

// ListWebhooks lists notification targets.
func (s *TenantService) ListWebhooks(ctx context.Context, tenantID string) ([]core.WebhookEndpoint, error) {
	return s.repo.ListWebhooks(ctx, tenantID)
}

// FleetService handles live location ingestion and read models.
type FleetService struct {
	repo   core.Repository
	geo    core.GeoIndex
	broker core.Broker
	meter  core.Meter
	clock  core.Clock
	logger *slog.Logger
	cfg    config.Config
}

// NewFleetService constructs the fleet service.
func NewFleetService(repo core.Repository, geo core.GeoIndex, broker core.Broker, meter core.Meter, clock core.Clock, cfg config.Config, logger *slog.Logger) *FleetService {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &FleetService{repo: repo, geo: geo, broker: broker, meter: meter, clock: clock, cfg: cfg, logger: logger}
}

// IngestLocation validates, persists and indexes a GPS ping and fans it out.
// callerDriverID is non-empty for driver-role credentials: a driver may only
// update their own location.
func (s *FleetService) IngestLocation(ctx context.Context, tenantID, callerDriverID string, ping core.LocationPing) (core.Driver, error) {
	if callerDriverID != "" && callerDriverID != ping.DriverID {
		return core.Driver{}, fmt.Errorf("%w: drivers may only report their own location", core.ErrForbidden)
	}
	if err := validatePoint(ping.Lat, ping.Lng); err != nil {
		return core.Driver{}, err
	}
	now := s.clock.Now()
	if ping.Timestamp.IsZero() {
		ping.Timestamp = now
	}
	age := now.Sub(ping.Timestamp)
	if age > s.cfg.MaxPingAge {
		return core.Driver{}, fmt.Errorf("%w: ping is %s old (max %s)", core.ErrStalePing, age.Round(time.Second), s.cfg.MaxPingAge)
	}
	if -age > s.cfg.MaxClockSkew {
		return core.Driver{}, fmt.Errorf("%w: ping timestamp is in the future", core.ErrValidation)
	}
	if ping.SpeedMPS < 0 {
		ping.SpeedMPS = 0
	}
	ping.ReceivedAt = now
	ping.Timestamp = ping.Timestamp.UTC()

	driver, err := s.repo.UpsertDriverLocation(ctx, tenantID, ping.DriverID, ping)
	if err != nil {
		return core.Driver{}, err
	}
	available := driver.Status == core.DriverAvailable
	if err := s.geo.Upsert(ctx, tenantID, driver.ID, core.Point{Lat: ping.Lat, Lng: ping.Lng},
		ping.Heading, ping.SpeedMPS, available, ping.Timestamp); err != nil {
		return core.Driver{}, fmt.Errorf("update geo index: %w", err)
	}
	if s.meter != nil {
		if err := s.meter.Incr(ctx, tenantID, core.UsageLocationPings, 1); err != nil {
			s.logger.WarnContext(ctx, "usage increment failed", "err", err)
		}
	}
	if s.broker != nil {
		ev := core.Event{
			ID: uuid.NewString(), Type: core.EventDriverLocation, TenantID: tenantID,
			DriverID: driver.ID, OccurredAt: now,
			Payload: map[string]any{
				"driver_id": driver.ID, "lat": ping.Lat, "lng": ping.Lng,
				"heading": ping.Heading, "speed": ping.SpeedMPS,
				"ts": ping.Timestamp.Format(time.RFC3339Nano), "available": available,
			},
		}
		if err := s.broker.Publish(ctx, tenantID, ev); err != nil {
			s.logger.WarnContext(ctx, "publish location failed", "err", err)
		}
	}
	s.logger.DebugContext(ctx, "location ingested",
		"tenant_id", tenantID, "driver_id", driver.ID, "lat", ping.Lat, "lng", ping.Lng)
	return driver, nil
}

// GetOrderOnly returns the order without audit/route payloads.
func (s *FleetService) GetOrderOnly(ctx context.Context, tenantID, orderID string) (core.Order, error) {
	return s.repo.GetOrder(ctx, tenantID, orderID)
}

// GetOrder returns one order scoped to the tenant.
func (s *FleetService) GetOrder(ctx context.Context, tenantID, orderID string) (core.Order, []core.OrderEvent, []core.RoutePoint, error) {
	order, err := s.repo.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		return core.Order{}, nil, nil, err
	}
	events, err := s.repo.ListOrderEvents(ctx, tenantID, orderID)
	if err != nil {
		return core.Order{}, nil, nil, err
	}
	route, err := s.repo.ListRoute(ctx, tenantID, orderID)
	if err != nil {
		return core.Order{}, nil, nil, err
	}
	return order, events, route, nil
}

// ListOrders returns a filtered list.
func (s *FleetService) ListOrders(ctx context.Context, tenantID string, f core.OrderFilter) ([]core.Order, error) {
	if f.Status != "" && !core.ValidOrderStatus(f.Status) {
		return nil, fmt.Errorf("%w: invalid status", core.ErrValidation)
	}
	return s.repo.ListOrders(ctx, tenantID, f)
}

func validatePoint(lat, lng float64) error {
	if lat < -90 || lat > 90 || lng < -180 || lng > 180 || (lat == 0 && lng == 0) {
		return fmt.Errorf("%w: invalid coordinate", core.ErrValidation)
	}
	return nil
}
