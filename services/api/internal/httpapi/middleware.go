package httpapi

import (
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/auth"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

type ctxKey string

const (
	ctxRequestID ctxKey = "request_id"
	ctxLogger    ctxKey = "logger"
	ctxIdentity  ctxKey = "identity"
)

func (a *API) requestContext() gin.HandlerFunc {
	return func(c *gin.Context) {
		rid := strings.TrimSpace(c.GetHeader("X-Request-ID"))
		if rid == "" || len(rid) > 128 {
			rid = uuid.NewString()
		}
		c.Set(string(ctxRequestID), rid)
		c.Header("X-Request-ID", rid)
		logger := a.deps.Logger.With("request_id", rid)
		c.Set(string(ctxLogger), logger)
		c.Next()
	}
}

func (a *API) accessLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		status := c.Writer.Status()
		attrs := []any{
			"service", a.deps.Config.ServiceName,
			"env", a.deps.Config.Env,
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"route", route,
			"status", status,
			"latency_ms", float64(time.Since(start).Microseconds()) / 1000.0,
			"bytes", c.Writer.Size(),
		}
		if id, ok := identityFrom(c); ok {
			attrs = append(attrs, "tenant_id", id.TenantID, "role", id.Role)
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, "errors", c.Errors.String())
		}
		a.deps.Metrics.ObserveHTTP(route, c.Request.Method, strconv.Itoa(status), start)
		requestLogger(c).Info("request", attrs...)
	}
}

func (a *API) recovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				requestLogger(c).Error("panic recovered", "panic", rec)
				a.fail(c, http.StatusInternalServerError, "internal_error", "internal server error")
				c.Abort()
			}
		}()
		c.Next()
	}
}

func (a *API) cors() gin.HandlerFunc {
	allowed := map[string]bool{}
	any := false
	for _, origin := range a.deps.Config.CORSOrigins {
		if origin == "*" {
			any = true
		}
		allowed[origin] = true
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" && (any || allowed[origin]) {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Vary", "Origin")
			c.Header("Access-Control-Allow-Methods", "GET,POST,PATCH,DELETE,OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Authorization,X-API-Key,X-Request-ID,Idempotency-Key,Content-Type")
			c.Header("Access-Control-Expose-Headers", "X-Request-ID,X-RateLimit-Limit,X-RateLimit-Remaining,X-RateLimit-Reset")
			c.Header("Access-Control-Max-Age", "600")
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func extractToken(c *gin.Context) string {
	if v := c.GetHeader("X-API-Key"); v != "" {
		return v
	}
	if v := c.GetHeader("Authorization"); v != "" {
		return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
	}
	return c.Query("token")
}

func (a *API) authenticate() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := extractToken(c)
		if token == "" {
			a.fail(c, http.StatusUnauthorized, "unauthorized", "missing credential")
			c.Abort()
			return
		}
		identity, err := a.deps.Auth.Authenticate(c.Request.Context(), token)
		if err != nil {
			requestLogger(c).Warn("authentication failed", "err", err)
			a.fail(c, http.StatusUnauthorized, "unauthorized", "invalid or expired credential")
			c.Abort()
			return
		}
		c.Set(string(ctxIdentity), identity)
		c.Next()
	}
}

func (a *API) requireRoles(roles ...core.Role) gin.HandlerFunc {
	allowed := map[core.Role]bool{}
	for _, r := range roles {
		allowed[r] = true
	}
	return func(c *gin.Context) {
		identity, ok := identityFrom(c)
		if !ok {
			a.fail(c, http.StatusUnauthorized, "unauthorized", "missing credential")
			c.Abort()
			return
		}
		if !allowed[identity.Role] {
			a.fail(c, http.StatusForbidden, "forbidden", "role not permitted for this operation")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (a *API) rateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, ok := identityFrom(c)
		if !ok {
			c.Next()
			return
		}
		result, err := a.deps.Limiter.Allow(c.Request.Context(), identity.TenantID, identity.RateLimitPerMin)
		if err != nil {
			// Fail open: a Redis blip must not take the API down. Alert on the
			// rate_limit_errors log line instead.
			requestLogger(c).Error("rate limiter unavailable", "err", err, "tenant_id", identity.TenantID)
			c.Next()
			return
		}
		c.Header("X-RateLimit-Limit", strconv.Itoa(result.Limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(result.Remaining))
		c.Header("X-RateLimit-Reset", strconv.Itoa(int(result.Reset.Seconds())))
		if !result.Allowed {
			a.deps.Metrics.RateLimitRejections.Inc()
			c.Header("Retry-After", strconv.Itoa(int(result.Reset.Seconds())))
			a.fail(c, http.StatusTooManyRequests, "rate_limited", "per-tenant rate limit exceeded")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (a *API) requireBootstrap() gin.HandlerFunc {
	return func(c *gin.Context) {
		configured := a.deps.Config.BootstrapToken
		if configured == "" {
			a.fail(c, http.StatusNotFound, "not_found", "tenant self-service is disabled")
			c.Abort()
			return
		}
		provided := c.GetHeader("X-Bootstrap-Token")
		if len(provided) != len(configured) ||
			subtle.ConstantTimeCompare([]byte(provided), []byte(configured)) != 1 {
			a.fail(c, http.StatusUnauthorized, "unauthorized", "invalid bootstrap token")
			c.Abort()
			return
		}
		c.Next()
	}
}

func requestLogger(c *gin.Context) *slog.Logger {
	if v, ok := c.Get(string(ctxLogger)); ok {
		if logger, ok := v.(*slog.Logger); ok {
			return logger
		}
	}
	return slog.Default()
}

func identityFrom(c *gin.Context) (auth.Identity, bool) {
	v, ok := c.Get(string(ctxIdentity))
	if !ok {
		return auth.Identity{}, false
	}
	id, ok := v.(auth.Identity)
	return id, ok
}

func (a *API) fail(c *gin.Context, status int, code, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{
		"code": code, "message": message, "request_id": requestID(c),
	}})
}

func (a *API) failErr(c *gin.Context, err error) {
	switch {
	case errors.Is(err, core.ErrValidation):
		a.fail(c, http.StatusBadRequest, "validation_failed", err.Error())
	case errors.Is(err, core.ErrStalePing):
		a.fail(c, http.StatusUnprocessableEntity, "stale_ping", err.Error())
	case errors.Is(err, core.ErrUnauthorized):
		a.fail(c, http.StatusUnauthorized, "unauthorized", "invalid credential")
	case errors.Is(err, core.ErrForbidden):
		a.fail(c, http.StatusForbidden, "forbidden", err.Error())
	case errors.Is(err, core.ErrNotFound):
		a.fail(c, http.StatusNotFound, "not_found", "resource not found")
	case errors.Is(err, core.ErrInvalidTransition):
		a.fail(c, http.StatusConflict, "invalid_transition", err.Error())
	case errors.Is(err, core.ErrConflict):
		a.fail(c, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, core.ErrIdempotencyConflict):
		a.fail(c, http.StatusConflict, "idempotency_conflict", "idempotency key was reused with a different payload")
	case errors.Is(err, core.ErrRateLimited):
		a.fail(c, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
	default:
		requestLogger(c).Error("request failed", "err", err)
		a.fail(c, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func requestID(c *gin.Context) string {
	if v, ok := c.Get(string(ctxRequestID)); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
