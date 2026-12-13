package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/waypoint/fleet-dispatch/services/api/internal/auth"
	"github.com/waypoint/fleet-dispatch/services/api/internal/config"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/dispatch"
	"github.com/waypoint/fleet-dispatch/services/api/internal/fakes"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
	"github.com/waypoint/fleet-dispatch/services/api/internal/ratelimit"
	"github.com/waypoint/fleet-dispatch/services/api/internal/service"
	"github.com/waypoint/fleet-dispatch/services/api/internal/wshub"
)

var testNow = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

type testServer struct {
	t      *testing.T
	router *gin.Engine
	server *httptest.Server
	repo   *fakes.Repo
	geo    *fakes.Geo
	broker *fakes.Broker
	meter  *fakes.Meter
	clock  *fakes.Clock
	hub    *wshub.Hub

	tenantA, tenantB core.Tenant
	adminA           string
	dispatcherA      string
	viewerA          string
	driverAToken     string
	adminB           string
	dispatcherB      string
	driverBToken     string
	driverAID        string
	driverBID        string
}

type testOptions struct {
	rateLimitA  int
	readyErr    error
	noBootstrap bool
}

func newTestServer(t *testing.T, opts testOptions) *testServer {
	t.Helper()
	gin.SetMode(gin.TestMode)
	clock := fakes.NewClock(testNow)
	repo := fakes.NewRepo(clock)
	geo := fakes.NewGeo(clock)
	locker := fakes.NewLocker()
	broker := fakes.NewBroker()
	meter := fakes.NewMeter(clock)
	m := metrics.New("test", "test", "test")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := config.Config{
		Env: "test", ServiceName: "test", Version: "test",
		JWTSecret: "test-secret-at-least-32-bytes-long!!", BootstrapToken: "bootstrap-secret",
		DispatchRadiusMeters: 5000, DispatchMaxCandidates: 25, MaxDispatchAttempts: 10,
		DriverStaleAfter: 90 * time.Second, MaxPingAge: 120 * time.Second,
		MaxClockSkew: 30 * time.Second, LockTTL: 8 * time.Second,
		DefaultRateLimitPerMin: 600, BaseFareCents: 250, PerKMCents: 120, PerMinuteCents: 25,
		PerDispatchCents: 5, PerPingCents: 1,
	}
	if opts.noBootstrap {
		cfg.BootstrapToken = ""
	}

	limitA := opts.rateLimitA
	if limitA == 0 {
		limitA = 600
	}
	tenantA := core.Tenant{ID: "tenant-a", Slug: "alpha", Name: "Alpha Fleet", Plan: "standard",
		RateLimitPerMin: limitA, Status: core.TenantStatusActive, CreatedAt: clock.Now()}
	tenantB := core.Tenant{ID: "tenant-b", Slug: "beta", Name: "Beta Fleet", Plan: "standard",
		RateLimitPerMin: 600, Status: core.TenantStatusActive, CreatedAt: clock.Now()}
	for _, tenant := range []core.Tenant{tenantA, tenantB} {
		if err := repo.CreateTenant(context.Background(), tenant); err != nil {
			t.Fatal(err)
		}
	}

	ts := &testServer{t: t, repo: repo, geo: geo, broker: broker, meter: meter, clock: clock,
		tenantA: tenantA, tenantB: tenantB}

	ts.adminA = ts.issueKey(tenantA.ID, core.RoleAdmin, "")
	ts.dispatcherA = ts.issueKey(tenantA.ID, core.RoleDispatcher, "")
	ts.viewerA = ts.issueKey(tenantA.ID, core.RoleViewer, "")
	ts.adminB = ts.issueKey(tenantB.ID, core.RoleAdmin, "")
	ts.dispatcherB = ts.issueKey(tenantB.ID, core.RoleDispatcher, "")

	driverA := ts.seedDriver(tenantA.ID, "Ava Driver", 37.7750, -122.4185)
	driverB := ts.seedDriver(tenantB.ID, "Ben Driver", 40.7128, -74.0060)
	ts.driverAID = driverA.ID
	ts.driverBID = driverB.ID
	ts.driverAToken = ts.issueKey(tenantA.ID, core.RoleDriver, driverA.ID)
	ts.driverBToken = ts.issueKey(tenantB.ID, core.RoleDriver, driverB.ID)

	engine := dispatch.NewEngine(repo, geo, locker, broker, nil, meter, m, clock, logger, dispatch.Config{
		RadiusMeters: 5000, MaxCandidates: 25, StaleAfter: 90 * time.Second,
		LockTTL: 8 * time.Second, MaxAttempts: 10,
		BaseFareCents: 250, PerKMCents: 120, PerMinuteCents: 25,
	})
	tenants := service.NewTenantService(repo, clock, cfg, logger)
	fleet := service.NewFleetService(repo, geo, broker, meter, clock, cfg, logger)
	usage := service.NewUsageService(repo, geo, meter, clock, cfg)
	hub := wshub.NewHub(broker, clock, logger, m)
	ts.hub = hub
	authenticator := auth.NewService(repo, cfg.JWTSecret, clock)

	ts.router = NewRouter(Deps{
		Config: cfg, Logger: logger, Metrics: m, Auth: authenticator,
		Limiter: ratelimit.NewMemory(clock), Engine: engine,
		Tenants: tenants, Fleet: fleet, Usage: usage, Hub: hub,
		Readiness: func(context.Context) error { return opts.readyErr },
	})
	t.Cleanup(hub.Close)
	return ts
}

func (ts *testServer) issueKey(tenantID string, role core.Role, driverID string) string {
	ts.t.Helper()
	var driverPtr *string
	if driverID != "" {
		driverPtr = &driverID
	}
	plaintext, key, err := auth.GenerateAPIKey(tenantID, string(role)+" key", role, driverPtr, ts.clock.Now())
	if err != nil {
		ts.t.Fatal(err)
	}
	if err := ts.repo.CreateAPIKey(context.Background(), key); err != nil {
		ts.t.Fatal(err)
	}
	return plaintext
}

func (ts *testServer) seedDriver(tenantID, name string, lat, lng float64) core.Driver {
	ts.t.Helper()
	driver := core.Driver{
		ID:       uuid.NewString(),
		TenantID: tenantID, Name: name, Phone: "+1415" + strings.ReplaceAll(uuid.NewString()[:8], "-", ""),
		VehicleType: "sedan", Status: core.DriverAvailable,
		CreatedAt: ts.clock.Now(), UpdatedAt: ts.clock.Now(),
	}
	if err := ts.repo.CreateDriver(context.Background(), driver); err != nil {
		ts.t.Fatal(err)
	}
	if err := ts.geo.Upsert(context.Background(), tenantID, driver.ID,
		core.Point{Lat: lat, Lng: lng}, 0, 9, true, ts.clock.Now()); err != nil {
		ts.t.Fatal(err)
	}
	return driver
}

func (ts *testServer) request(method, path, token string, body any, headers map[string]string) *httptest.ResponseRecorder {
	ts.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			ts.t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-API-Key", token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	ts.router.ServeHTTP(w, req)
	return w
}

func (ts *testServer) json(w *httptest.ResponseRecorder, target any) {
	ts.t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), target); err != nil {
		ts.t.Fatalf("decode response (%d): %v body=%s", w.Code, err, w.Body.String())
	}
}

func (ts *testServer) startHTTP() *httptest.Server {
	ts.t.Helper()
	ts.server = httptest.NewServer(ts.router)
	ts.t.Cleanup(ts.server.Close)
	return ts.server
}

type orderBody struct {
	Order   core.Order `json:"order"`
	Matched bool       `json:"matched"`
}

func createOrderBody(name string) map[string]any {
	return map[string]any{
		"customer_name": name,
		"pickup":        map[string]float64{"lat": 37.7752, "lng": -122.4180},
		"dropoff":       map[string]float64{"lat": 37.8020, "lng": -122.4180},
	}
}

func TestFullDispatchFlowOverHTTP(t *testing.T) {
	ts := newTestServer(t, testOptions{})

	// Driver reports a fresh location using a driver-scoped key.
	ping := map[string]any{"lat": 37.7751, "lng": -122.4184, "heading": 90, "speed": 9}
	w := ts.request(http.MethodPost, "/v1/drivers/location", ts.driverAToken, ping, nil)
	if w.Code != http.StatusAccepted {
		t.Fatalf("location status = %d body=%s", w.Code, w.Body.String())
	}

	// Dispatcher creates an order: should match the seeded driver atomically.
	w = ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("Ada Lovelace"), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("order status = %d body=%s", w.Code, w.Body.String())
	}
	var created orderBody
	ts.json(w, &created)
	if !created.Matched || created.Order.Status != core.OrderAssigned {
		t.Fatalf("expected assigned order, got %+v", created)
	}
	if created.Order.AssignedDriverID == nil || *created.Order.AssignedDriverID != ts.driverAID {
		t.Fatalf("assigned to %v, want %s", created.Order.AssignedDriverID, ts.driverAID)
	}
	if created.Order.SurgeMultiplier < 1 || created.Order.ETASeconds <= 0 {
		t.Fatalf("missing quote: %+v", created.Order)
	}

	// Driver can read its assigned order, including audit + route history.
	w = ts.request(http.MethodGet, "/v1/orders/"+created.Order.ID, ts.driverAToken, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get order status = %d body=%s", w.Code, w.Body.String())
	}
	var detail struct {
		Order  core.Order        `json:"order"`
		Events []core.OrderEvent `json:"events"`
		Route  []core.RoutePoint `json:"route"`
	}
	ts.json(w, &detail)
	if len(detail.Events) < 2 {
		t.Fatalf("expected audit events, got %d", len(detail.Events))
	}

	// Advance the state machine as the assigned driver.
	for _, to := range []string{"PICKED_UP", "IN_TRANSIT", "COMPLETED"} {
		w = ts.request(http.MethodPost, "/v1/orders/"+created.Order.ID+"/transition", ts.driverAToken,
			map[string]any{"to": to}, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("transition %s status = %d body=%s", to, w.Code, w.Body.String())
		}
	}
	w = ts.request(http.MethodPost, "/v1/orders/"+created.Order.ID+"/transition", ts.dispatcherA,
		map[string]any{"to": "CANCELLED"}, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("completed -> cancelled should conflict, got %d", w.Code)
	}

	// Usage reflects the flow.
	w = ts.request(http.MethodGet, "/v1/usage", ts.viewerA, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("usage status = %d body=%s", w.Code, w.Body.String())
	}
	var summary core.UsageSummary
	ts.json(w, &summary)
	if summary.Metrics["dispatches_count"] != 1 || summary.Metrics["location_pings_count"] != 1 ||
		summary.Metrics["orders_completed"] != 1 {
		t.Fatalf("unexpected usage: %+v", summary.Metrics)
	}
	if summary.ActiveDrivers != 1 {
		t.Fatalf("active drivers = %d, want 1", summary.ActiveDrivers)
	}
	if summary.EstimatedCents != 1*5+1*1 {
		t.Fatalf("estimated cents = %d, want 6", summary.EstimatedCents)
	}
}

func TestRBACAndTenantIsolation(t *testing.T) {
	ts := newTestServer(t, testOptions{})

	// Missing credential.
	if w := ts.request(http.MethodGet, "/v1/orders", "", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token = %d, want 401", w.Code)
	}
	// Viewer cannot create orders or keys.
	if w := ts.request(http.MethodPost, "/v1/orders", ts.viewerA, createOrderBody("X"), nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer create order = %d, want 403", w.Code)
	}
	if w := ts.request(http.MethodPost, "/v1/api-keys", ts.viewerA, map[string]any{"role": "viewer"}, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer create key = %d, want 403", w.Code)
	}
	// Dispatcher cannot manage credentials.
	if w := ts.request(http.MethodPost, "/v1/api-keys", ts.dispatcherA, map[string]any{"role": "viewer"}, nil); w.Code != http.StatusForbidden {
		t.Fatalf("dispatcher create key = %d, want 403", w.Code)
	}

	w := ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("Grace Hopper"), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create order = %d body=%s", w.Code, w.Body.String())
	}
	var created orderBody
	ts.json(w, &created)

	// Tenant B can never read tenant A's order.
	if w := ts.request(http.MethodGet, "/v1/orders/"+created.Order.ID, ts.adminB, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant get = %d, want 404 (body=%s)", w.Code, w.Body.String())
	}
	// Tenant B's usage is separate.
	if w := ts.request(http.MethodGet, "/v1/usage", ts.adminB, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("tenant B usage = %d", w.Code)
	} else {
		var summary core.UsageSummary
		ts.json(w, &summary)
		if summary.Metrics["dispatches_count"] != 0 || summary.TenantID != ts.tenantB.ID {
			t.Fatalf("tenant B saw tenant A usage: %+v", summary)
		}
	}

	// A driver may not write another driver's location, even in the same tenant.
	second := ts.seedDriver(ts.tenantA.ID, "Oscar Driver", 37.77, -122.42)
	w = ts.request(http.MethodPost, "/v1/drivers/location", ts.driverAToken,
		map[string]any{"driver_id": second.ID, "lat": 37.77, "lng": -122.42}, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("driver spoofing = %d, want 403 (body=%s)", w.Code, w.Body.String())
	}

	// Drivers only list their own orders; the new unassigned order is hidden.
	w = ts.request(http.MethodGet, "/v1/orders", ts.driverAToken, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("driver list = %d", w.Code)
	}
	var listed struct {
		Orders []core.Order `json:"orders"`
	}
	ts.json(w, &listed)
	for _, o := range listed.Orders {
		if o.AssignedDriverID == nil || *o.AssignedDriverID != ts.driverAID {
			t.Fatalf("driver saw unassigned/foreign order %s", o.ID)
		}
	}

	// Revocation takes effect immediately.
	w = ts.request(http.MethodDelete, "/v1/api-keys/"+keyIDFromToken(t, ts, ts.dispatcherA), ts.adminA, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("revoke = %d body=%s", w.Code, w.Body.String())
	}
	if w := ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("Revoked"), nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key request = %d, want 401", w.Code)
	}
}

// keyIDFromToken looks up the key id for a plaintext key through the repository.
func keyIDFromToken(t *testing.T, ts *testServer, token string) string {
	t.Helper()
	keys, err := ts.repo.ListAPIKeys(context.Background(), ts.tenantA.ID)
	if err != nil {
		t.Fatal(err)
	}
	hash := auth.HashAPIKey(token)
	for _, k := range keys {
		if len(k.Hash) == len(hash) && string(k.Hash) == string(hash) {
			return k.ID
		}
	}
	t.Fatal("key not found")
	return ""
}

func TestInvalidAndStaleLocationPings(t *testing.T) {
	ts := newTestServer(t, testOptions{})
	old := testNow.Add(-10 * time.Minute)
	future := testNow.Add(5 * time.Minute)

	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"stale", map[string]any{"lat": 37.77, "lng": -122.41, "timestamp": old.Format(time.RFC3339)}, http.StatusUnprocessableEntity},
		{"future", map[string]any{"lat": 37.77, "lng": -122.41, "timestamp": future.Format(time.RFC3339)}, http.StatusBadRequest},
		{"bad coords", map[string]any{"lat": 999, "lng": -122.41}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		w := ts.request(http.MethodPost, "/v1/drivers/location", ts.driverAToken, tc.body, nil)
		if w.Code != tc.want {
			t.Errorf("%s: status = %d, want %d body=%s", tc.name, w.Code, tc.want, w.Body.String())
		}
	}
}

func TestPerTenantRateLimit(t *testing.T) {
	ts := newTestServer(t, testOptions{rateLimitA: 3})
	for i := 0; i < 3; i++ {
		if w := ts.request(http.MethodGet, "/v1/orders", ts.viewerA, nil, nil); w.Code != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, w.Code)
		}
	}
	w := ts.request(http.MethodGet, "/v1/orders", ts.viewerA, nil, nil)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
	// Another tenant is unaffected.
	if w := ts.request(http.MethodGet, "/v1/orders", ts.adminB, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("tenant B should not be limited, got %d", w.Code)
	}
}

func TestBootstrapTenantAndHealth(t *testing.T) {
	ts := newTestServer(t, testOptions{})
	if w := ts.request(http.MethodGet, "/healthz", "", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("healthz = %d", w.Code)
	}
	if w := ts.request(http.MethodGet, "/readyz", "", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("readyz = %d", w.Code)
	}

	if w := ts.request(http.MethodPost, "/v1/tenants", "", map[string]any{
		"slug": "gamma", "name": "Gamma Fleet",
	}, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("bootstrap without token = %d, want 401", w.Code)
	}

	w := ts.request(http.MethodPost, "/v1/tenants", "", map[string]any{
		"slug": "gamma", "name": "Gamma Fleet", "rate_limit_per_min": 100,
	}, map[string]string{"X-Bootstrap-Token": "bootstrap-secret"})
	if w.Code != http.StatusCreated {
		t.Fatalf("bootstrap = %d body=%s", w.Code, w.Body.String())
	}
	var created struct {
		Tenant core.Tenant `json:"tenant"`
		APIKey string      `json:"api_key"`
	}
	ts.json(w, &created)
	if created.Tenant.Slug != "gamma" || !strings.HasPrefix(created.APIKey, "fdk_") {
		t.Fatalf("unexpected bootstrap response: %+v", created)
	}
	// The returned admin key works and is tenant scoped.
	if w := ts.request(http.MethodGet, "/v1/usage", created.APIKey, nil, nil); w.Code != http.StatusOK {
		t.Fatalf("new tenant usage = %d body=%s", w.Code, w.Body.String())
	}
}

func TestBootstrapDisabledAndReadinessFailure(t *testing.T) {
	ts := newTestServer(t, testOptions{noBootstrap: true, readyErr: fmt.Errorf("redis down")})
	w := ts.request(http.MethodPost, "/v1/tenants", "", map[string]any{"slug": "nope", "name": "Nope"}, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("disabled bootstrap = %d, want 404", w.Code)
	}
	if w := ts.request(http.MethodGet, "/readyz", "", nil, nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz with failure = %d, want 503", w.Code)
	}
	if w := ts.request(http.MethodGet, "/healthz", "", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("healthz should stay 200, got %d", w.Code)
	}
}

func TestOrderIdempotencyOverHTTP(t *testing.T) {
	ts := newTestServer(t, testOptions{})
	headers := map[string]string{"Idempotency-Key": "abc-123"}
	w1 := ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("Idem"), headers)
	if w1.Code != http.StatusCreated {
		t.Fatalf("first create = %d body=%s", w1.Code, w1.Body.String())
	}
	var first, second orderBody
	ts.json(w1, &first)
	w2 := ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("Idem"), headers)
	ts.json(w2, &second)
	if first.Order.ID != second.Order.ID {
		t.Fatalf("idempotent replay created a new order: %s vs %s", first.Order.ID, second.Order.ID)
	}
	w3 := ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("Different"), headers)
	if w3.Code != http.StatusConflict {
		t.Fatalf("idempotency mismatch = %d, want 409", w3.Code)
	}
}

// --- WebSocket tests -------------------------------------------------------

func dialWS(t *testing.T, server *httptest.Server, token, orderID string) *websocket.Conn {
	t.Helper()
	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/ws/track?token=" + url.QueryEscape(token)
	if orderID != "" {
		u += "&order_id=" + url.QueryEscape(orderID)
	}
	conn, resp, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("websocket dial failed (status %d): %v", status, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readWS(t *testing.T, conn *websocket.Conn, timeout time.Duration) map[string]any {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read websocket: %v", err)
	}
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode websocket message: %v", err)
	}
	return msg
}

func expectNoWSMessage(t *testing.T, conn *websocket.Conn, timeout time.Duration) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	if _, raw, err := conn.ReadMessage(); err == nil {
		t.Fatalf("expected no message, got %s", raw)
	}
}

func TestWebSocketTenantIsolationAndFilters(t *testing.T) {
	ts := newTestServer(t, testOptions{})
	server := ts.startHTTP()

	// Subscribe both tenants.
	sockA := dialWS(t, server, ts.adminA, "")
	sockB := dialWS(t, server, ts.adminB, "")
	if helloA := readWS(t, sockA, 2*time.Second); helloA["type"] != "hello" {
		t.Fatalf("expected hello, got %v", helloA)
	}
	if helloB := readWS(t, sockB, 2*time.Second); helloB["type"] != "hello" {
		t.Fatalf("expected hello, got %v", helloB)
	}

	eventA := core.Event{
		ID: "evt-a", Type: core.EventDriverLocation, TenantID: ts.tenantA.ID,
		DriverID: ts.driverAID, OccurredAt: testNow,
		Payload: map[string]any{"driver_id": ts.driverAID, "lat": 37.77, "lng": -122.41},
	}
	if err := ts.broker.Publish(context.Background(), ts.tenantA.ID, eventA); err != nil {
		t.Fatal(err)
	}
	msg := readWS(t, sockA, 2*time.Second)
	if msg["type"] != core.EventDriverLocation || msg["driver_id"] != ts.driverAID {
		t.Fatalf("unexpected tenant A message: %v", msg)
	}
	// Tenant B must never receive tenant A's event.
	expectNoWSMessage(t, sockB, 400*time.Millisecond)

	// A driver only sees their own events.
	driverSock := dialWS(t, server, ts.driverAToken, "")
	if hello := readWS(t, driverSock, 2*time.Second); hello["type"] != "hello" {
		t.Fatalf("expected hello, got %v", hello)
	}
	_ = ts.broker.Publish(context.Background(), ts.tenantA.ID, eventA)
	if msg := readWS(t, driverSock, 2*time.Second); msg["driver_id"] != ts.driverAID {
		t.Fatalf("driver did not receive own event: %v", msg)
	}
	otherDriverEvent := core.Event{
		ID: "evt-other", Type: core.EventDriverLocation, TenantID: ts.tenantA.ID,
		DriverID: "someone-else", OccurredAt: testNow,
		Payload: map[string]any{"driver_id": "someone-else", "lat": 1, "lng": 2},
	}
	_ = ts.broker.Publish(context.Background(), ts.tenantA.ID, otherDriverEvent)
	expectNoWSMessage(t, driverSock, 400*time.Millisecond)

	// Order-filtered clients only receive that order.
	w := ts.request(http.MethodPost, "/v1/orders", ts.dispatcherA, createOrderBody("WS Filter"), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create order = %d body=%s", w.Code, w.Body.String())
	}
	var order orderBody
	ts.json(w, &order)
	orderSock := dialWS(t, server, ts.adminA, order.Order.ID)
	if hello := readWS(t, orderSock, 2*time.Second); hello["type"] != "hello" {
		t.Fatalf("expected hello, got %v", hello)
	}
	_ = ts.broker.Publish(context.Background(), ts.tenantA.ID, core.Event{
		ID: "mine", Type: core.EventOrderUpdated, TenantID: ts.tenantA.ID,
		OrderID: order.Order.ID, Payload: map[string]any{"status": "PICKED_UP"}, OccurredAt: testNow,
	})
	if msg := readWS(t, orderSock, 2*time.Second); msg["order_id"] != order.Order.ID {
		t.Fatalf("order filter received wrong message: %v", msg)
	}
	_ = ts.broker.Publish(context.Background(), ts.tenantA.ID, core.Event{
		ID: "other", Type: core.EventOrderUpdated, TenantID: ts.tenantA.ID,
		OrderID: "different-order", Payload: map[string]any{"status": "ASSIGNED"}, OccurredAt: testNow,
	})
	expectNoWSMessage(t, orderSock, 400*time.Millisecond)
}

func TestWebSocketRejectsUnauthenticated(t *testing.T) {
	ts := newTestServer(t, testOptions{})
	server := ts.startHTTP()
	u := "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/ws/track?token=bogus"
	_, resp, err := websocket.DefaultDialer.Dial(u, nil)
	if err == nil {
		t.Fatal("expected dial to fail")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %+v", resp)
	}
}

func TestMeReturnsScopedIdentity(t *testing.T) {
	ts := newTestServer(t, testOptions{})

	w := ts.request(http.MethodGet, "/v1/me", ts.dispatcherA, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /v1/me status = %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		TenantID      string `json:"tenant_id"`
		TenantSlug    string `json:"tenant_slug"`
		Role          string `json:"role"`
		CanDispatch   bool   `json:"can_dispatch"`
		CanAdminister bool   `json:"can_administer"`
	}
	ts.json(w, &body)
	if body.TenantID != ts.tenantA.ID || body.TenantSlug != ts.tenantA.Slug {
		t.Fatalf("unexpected tenant identity: %+v", body)
	}
	if body.Role != string(core.RoleDispatcher) || !body.CanDispatch || body.CanAdminister {
		t.Fatalf("unexpected role capabilities: %+v", body)
	}
}
