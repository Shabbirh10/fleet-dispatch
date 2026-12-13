package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/dispatch"
)

func (a *API) ingestLocation(c *gin.Context) {
	identity, _ := identityFrom(c)
	var req locationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	driverID := strings.TrimSpace(req.DriverID)
	if identity.Role == core.RoleDriver {
		if driverID == "" {
			driverID = identity.DriverID
		}
	}
	if driverID == "" {
		a.fail(c, http.StatusBadRequest, "validation_failed", "driver_id is required")
		return
	}
	if _, err := uuid.Parse(driverID); err != nil {
		a.fail(c, http.StatusBadRequest, "validation_failed", "driver_id must be a uuid")
		return
	}
	ping := core.LocationPing{
		DriverID: driverID, Lat: req.Lat, Lng: req.Lng,
		Heading: req.Heading, SpeedMPS: req.Speed,
	}
	if req.Timestamp != nil {
		ping.Timestamp = *req.Timestamp
	}
	driver, err := a.deps.Fleet.IngestLocation(c.Request.Context(), identity.TenantID, identity.DriverID, ping)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"accepted": true, "driver": driver})
}

func (a *API) createOrder(c *gin.Context) {
	identity, _ := identityFrom(c)
	var req createOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	idem := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if idem == "" {
		idem = strings.TrimSpace(c.GetHeader("X-Idempotency-Key"))
	}
	order, matched, err := a.deps.Engine.CreateOrder(c.Request.Context(), identity.TenantID, dispatch.CreateOrderInput{
		ExternalRef: req.ExternalRef, CustomerName: req.CustomerName, CustomerPhone: req.CustomerPhone,
		Pickup: req.Pickup, Dropoff: req.Dropoff,
		PickupAddress: req.PickupAddress, DropoffAddress: req.DropoffAddress,
		IdempotencyKey: idem,
	}, core.Actor{Role: identity.Role, ID: identity.KeyID, DriverID: identity.DriverID})
	if err != nil {
		a.failErr(c, err)
		return
	}
	status := http.StatusAccepted
	if matched {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"order": order, "matched": matched})
}

func (a *API) listOrders(c *gin.Context) {
	identity, _ := identityFrom(c)
	filter := core.OrderFilter{
		Status: core.OrderStatus(c.Query("status")),
		Limit:  parseIntDefault(c.Query("limit"), 50),
		Offset: parseIntDefault(c.Query("offset"), 0),
	}
	if filter.DriverID = c.Query("driver_id"); identity.Role == core.RoleDriver {
		// Drivers can only ever see their own orders.
		filter.DriverID = identity.DriverID
	}
	orders, err := a.deps.Fleet.ListOrders(c.Request.Context(), identity.TenantID, filter)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"orders": orders, "count": len(orders)})
}

func (a *API) getOrder(c *gin.Context) {
	identity, _ := identityFrom(c)
	id := c.Param("id")
	if _, err := uuid.Parse(id); err != nil {
		a.fail(c, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	order, events, route, err := a.deps.Fleet.GetOrder(c.Request.Context(), identity.TenantID, id)
	if err != nil {
		a.failErr(c, err)
		return
	}
	if identity.Role == core.RoleDriver {
		if order.AssignedDriverID == nil || *order.AssignedDriverID != identity.DriverID {
			a.fail(c, http.StatusNotFound, "not_found", "resource not found")
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"order": order, "events": events, "route": route})
}

func (a *API) transitionOrder(c *gin.Context) {
	identity, _ := identityFrom(c)
	id := c.Param("id")
	if _, err := uuid.Parse(id); err != nil {
		a.fail(c, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	var req transitionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	to := core.OrderStatus(strings.ToUpper(strings.TrimSpace(req.To)))
	if !core.ValidOrderStatus(to) {
		a.fail(c, http.StatusBadRequest, "validation_failed", "unknown target status")
		return
	}

	order, err := a.deps.Fleet.GetOrderOnly(c.Request.Context(), identity.TenantID, id)
	if err != nil {
		a.failErr(c, err)
		return
	}
	if identity.Role == core.RoleDriver {
		if order.AssignedDriverID == nil || *order.AssignedDriverID != identity.DriverID {
			a.fail(c, http.StatusNotFound, "not_found", "resource not found")
			return
		}
		switch to {
		case core.OrderPickedUp, core.OrderInTransit, core.OrderCompleted:
		default:
			a.fail(c, http.StatusForbidden, "forbidden", "drivers may only advance their assigned trip")
			return
		}
	}

	updated, err := a.deps.Engine.Transition(c.Request.Context(), identity.TenantID, id, to, req.Reason,
		core.Actor{Role: identity.Role, ID: identity.KeyID, DriverID: identity.DriverID})
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"order": updated})
}

func (a *API) getUsage(c *gin.Context) {
	identity, _ := identityFrom(c)
	summary, err := a.deps.Usage.Summary(c.Request.Context(), identity.TenantID, c.Query("day"))
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, summary)
}

func (a *API) healthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok", "service": a.deps.Config.ServiceName})
}

func (a *API) readyz(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	if err := a.deps.Readiness(ctx); err != nil {
		requestLogger(c).Error("readiness check failed", "err", err)
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ready"})
}

func driverStatus(v string) core.DriverStatus {
	switch core.DriverStatus(strings.ToLower(v)) {
	case core.DriverAvailable:
		return core.DriverAvailable
	case core.DriverBusy:
		return core.DriverBusy
	case core.DriverOffline:
		return core.DriverOffline
	default:
		return ""
	}
}

func parseIntDefault(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return n
}
