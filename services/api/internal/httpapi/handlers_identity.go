package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// me exposes the authenticated identity so operator UIs can render
// role-appropriate controls without guessing from failed requests.
func (a *API) me(c *gin.Context) {
	identity, ok := identityFrom(c)
	if !ok {
		a.fail(c, http.StatusUnauthorized, "unauthorized", "missing credential")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"tenant_id":      identity.TenantID,
		"tenant_slug":    identity.TenantSlug,
		"role":           identity.Role,
		"driver_id":      identity.DriverID,
		"key_id":         identity.KeyID,
		"auth_method":    identity.Method,
		"rate_limit":     identity.RateLimitPerMin,
		"can_dispatch":   identity.Role.CanDispatch(),
		"can_administer": identity.Role.CanManageTenant(),
	})
}
