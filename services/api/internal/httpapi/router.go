package httpapi

import (
	"fmt"
	"strings"
	"time"

	"github.com/waypoint/fleet-dispatch/services/api/internal/auth"
	"github.com/waypoint/fleet-dispatch/services/api/internal/config"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/dispatch"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
	"github.com/waypoint/fleet-dispatch/services/api/internal/ratelimit"
	"github.com/waypoint/fleet-dispatch/services/api/internal/service"
	"github.com/waypoint/fleet-dispatch/services/api/internal/wshub"

	"context"
	"log/slog"

	"github.com/gin-gonic/gin"
)

// Deps are the router's collaborators.
type Deps struct {
	Config    config.Config
	Logger    *slog.Logger
	Metrics   *metrics.Metrics
	Auth      auth.Authenticator
	Limiter   ratelimit.Limiter
	Engine    *dispatch.Engine
	Tenants   *service.TenantService
	Fleet     *service.FleetService
	Usage     *service.UsageService
	Hub       *wshub.Hub
	Readiness func(context.Context) error
}

// API is the HTTP transport layer.
type API struct {
	deps Deps
}

// NewRouter builds the gin router with middleware and routes.
func NewRouter(d Deps) *gin.Engine {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	a := &API{deps: d}

	if d.Config.Env != "" && d.Config.Env != "development" && d.Config.Env != "test" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.New()
	r.RedirectTrailingSlash = false
	r.HandleMethodNotAllowed = false
	_ = r.SetTrustedProxies(nil)

	r.Use(a.requestContext(), a.recovery(), a.accessLog(), a.cors())

	r.GET("/healthz", a.healthz)
	r.GET("/readyz", a.readyz)
	r.GET("/metrics", gin.WrapH(a.deps.Metrics.Handler()))
	r.POST("/v1/tenants", a.requireBootstrap(), a.createTenant)

	v1 := r.Group("/v1")
	v1.Use(a.authenticate(), a.rateLimit())
	{
		v1.GET("/me", a.me)
		v1.GET("/ws/track", a.wsTrack)

		v1.POST("/api-keys", a.requireRoles(core.RoleAdmin), a.createAPIKey)
		v1.GET("/api-keys", a.requireRoles(core.RoleAdmin), a.listAPIKeys)
		v1.DELETE("/api-keys/:id", a.requireRoles(core.RoleAdmin), a.revokeAPIKey)

		v1.POST("/drivers", a.requireRoles(core.RoleAdmin, core.RoleDispatcher), a.createDriver)
		v1.GET("/drivers", a.requireRoles(core.RoleAdmin, core.RoleDispatcher, core.RoleViewer), a.listDrivers)
		v1.POST("/drivers/location", a.ingestLocation)

		v1.POST("/orders", a.requireRoles(core.RoleAdmin, core.RoleDispatcher), a.createOrder)
		v1.GET("/orders", a.listOrders)
		v1.GET("/orders/:id", a.getOrder)
		v1.POST("/orders/:id/transition", a.requireRoles(core.RoleAdmin, core.RoleDispatcher, core.RoleDriver), a.transitionOrder)

		v1.GET("/usage", a.requireRoles(core.RoleAdmin, core.RoleViewer), a.getUsage)

		v1.POST("/webhooks", a.requireRoles(core.RoleAdmin), a.createWebhook)
		v1.GET("/webhooks", a.requireRoles(core.RoleAdmin), a.listWebhooks)
	}
	return r
}

// --- DTOs ------------------------------------------------------------------

type createTenantRequest struct {
	Slug            string `json:"slug" binding:"required"`
	Name            string `json:"name" binding:"required"`
	Plan            string `json:"plan"`
	RateLimitPerMin int    `json:"rate_limit_per_min"`
}

type createAPIKeyRequest struct {
	Name     string `json:"name"`
	Role     string `json:"role" binding:"required"`
	DriverID string `json:"driver_id"`
}

type createDriverRequest struct {
	Name        string `json:"name" binding:"required"`
	Phone       string `json:"phone" binding:"required"`
	VehicleType string `json:"vehicle_type"`
}

type locationRequest struct {
	DriverID  string     `json:"driver_id"`
	Lat       float64    `json:"lat"`
	Lng       float64    `json:"lng"`
	Heading   float64    `json:"heading"`
	Speed     float64    `json:"speed"`
	Timestamp *time.Time `json:"timestamp"`
}

type createOrderRequest struct {
	ExternalRef    string     `json:"external_ref"`
	CustomerName   string     `json:"customer_name" binding:"required"`
	CustomerPhone  string     `json:"customer_phone"`
	Pickup         core.Point `json:"pickup"`
	Dropoff        core.Point `json:"dropoff"`
	PickupAddress  string     `json:"pickup_address"`
	DropoffAddress string     `json:"dropoff_address"`
}

type transitionRequest struct {
	To     string `json:"to" binding:"required"`
	Reason string `json:"reason"`
}

type webhookRequest struct {
	URL    string   `json:"url" binding:"required"`
	Events []string `json:"events"`
}

func parseRole(raw string) (core.Role, error) {
	role := core.Role(strings.ToLower(strings.TrimSpace(raw)))
	if !role.Valid() {
		return "", fmt.Errorf("%w: role must be one of admin, dispatcher, driver, viewer", core.ErrValidation)
	}
	return role, nil
}
