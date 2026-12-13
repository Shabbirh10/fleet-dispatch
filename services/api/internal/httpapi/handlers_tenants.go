package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func (a *API) createTenant(c *gin.Context) {
	var req createTenantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	tenant, plaintext, key, err := a.deps.Tenants.CreateTenant(c.Request.Context(),
		req.Slug, req.Name, req.Plan, req.RateLimitPerMin)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"tenant":  tenant,
		"api_key": plaintext,
		"key": gin.H{
			"id":     key.ID,
			"role":   key.Role,
			"prefix": key.Prefix,
		},
		"notice": "store this API key securely; it cannot be retrieved again",
	})
}

func (a *API) createAPIKey(c *gin.Context) {
	identity, ok := identityFrom(c)
	if !ok {
		a.fail(c, http.StatusUnauthorized, "unauthorized", "missing credential")
		return
	}
	var req createAPIKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	role, err := parseRole(req.Role)
	if err != nil {
		a.failErr(c, err)
		return
	}
	plaintext, key, err := a.deps.Tenants.CreateAPIKey(c.Request.Context(), identity.TenantID, req.Name, role, req.DriverID)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"api_key": plaintext,
		"key":     key,
		"notice":  "store this API key securely; it cannot be retrieved again",
	})
}

func (a *API) listAPIKeys(c *gin.Context) {
	identity, _ := identityFrom(c)
	keys, err := a.deps.Tenants.ListAPIKeys(c.Request.Context(), identity.TenantID)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"api_keys": keys, "count": len(keys)})
}

func (a *API) revokeAPIKey(c *gin.Context) {
	identity, _ := identityFrom(c)
	id := c.Param("id")
	if _, err := uuid.Parse(id); err != nil {
		a.fail(c, http.StatusNotFound, "not_found", "resource not found")
		return
	}
	if err := a.deps.Tenants.RevokeAPIKey(c.Request.Context(), identity.TenantID, id); err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"revoked": true, "id": id})
}

func (a *API) createDriver(c *gin.Context) {
	identity, _ := identityFrom(c)
	var req createDriverRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	driver, err := a.deps.Tenants.CreateDriver(c.Request.Context(), identity.TenantID, req.Name, req.Phone, req.VehicleType)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"driver": driver})
}

func (a *API) listDrivers(c *gin.Context) {
	identity, _ := identityFrom(c)
	drivers, err := a.deps.Tenants.ListDrivers(c.Request.Context(), identity.TenantID, driverStatus(c.Query("status")))
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"drivers": drivers, "count": len(drivers)})
}

func (a *API) createWebhook(c *gin.Context) {
	identity, _ := identityFrom(c)
	var req webhookRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		a.fail(c, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	webhook, err := a.deps.Tenants.CreateWebhook(c.Request.Context(), identity.TenantID, req.URL, req.Events)
	if err != nil {
		a.failErr(c, err)
		return
	}
	// The signing secret is returned once so the receiver can verify HMACs.
	c.JSON(http.StatusCreated, gin.H{
		"webhook": webhook,
		"secret":  webhook.Secret,
	})
}

func (a *API) listWebhooks(c *gin.Context) {
	identity, _ := identityFrom(c)
	hooks, err := a.deps.Tenants.ListWebhooks(c.Request.Context(), identity.TenantID)
	if err != nil {
		a.failErr(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"webhooks": hooks, "count": len(hooks)})
}
