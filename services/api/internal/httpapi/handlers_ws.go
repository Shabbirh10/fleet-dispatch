package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/waypoint/fleet-dispatch/services/api/internal/wshub"
)

func (a *API) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser client (curl, native app, test)
	}
	for _, allowed := range a.deps.Config.CORSOrigins {
		if allowed == "*" || strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

func (a *API) wsTrack(c *gin.Context) {
	identity, ok := identityFrom(c)
	if !ok {
		a.fail(c, http.StatusUnauthorized, "unauthorized", "missing credential")
		return
	}
	orderID := strings.TrimSpace(c.Query("order_id"))
	if orderID != "" {
		if _, err := uuid.Parse(orderID); err != nil {
			a.fail(c, http.StatusBadRequest, "validation_failed", "order_id must be a uuid")
			return
		}
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     a.originAllowed,
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		requestLogger(c).Warn("websocket upgrade failed", "err", err)
		return
	}
	requestLogger(c).Info("websocket connected",
		"tenant_id", identity.TenantID, "role", identity.Role,
		"driver_id", identity.DriverID, "order_id", orderID)
	a.deps.Hub.Serve(conn, wshub.Subscriber{
		TenantID: identity.TenantID, Role: identity.Role,
		DriverID: identity.DriverID, OrderID: orderID,
	})
}
