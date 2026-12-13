// Package worker runs background jobs: stale-driver eviction, dispatch retries,
// usage flushing and webhook delivery.
package worker

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/dispatch"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
)

// Config controls worker timings.
type Config struct {
	StaleAfter     time.Duration
	MaxAttempts    int
	EvictInterval  time.Duration
	RetryInterval  time.Duration
	FlushInterval  time.Duration
	WebhookTimeout time.Duration
}

// Worker owns the background loops.
type Worker struct {
	repo    core.Repository
	geo     core.GeoIndex
	meter   core.Meter
	queue   core.TaskQueue
	engine  *dispatch.Engine
	clock   core.Clock
	metrics *metrics.Metrics
	logger  *slog.Logger
	cfg     Config
	client  *http.Client
	group   string
	name    string
}

// New builds a worker.
func New(
	repo core.Repository, geo core.GeoIndex, meter core.Meter, queue core.TaskQueue,
	engine *dispatch.Engine, clock core.Clock, m *metrics.Metrics,
	logger *slog.Logger, cfg Config, group, name string,
) *Worker {
	if clock == nil {
		clock = core.SystemClock{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.EvictInterval <= 0 {
		cfg.EvictInterval = 15 * time.Second
	}
	if cfg.RetryInterval <= 0 {
		cfg.RetryInterval = 5 * time.Second
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 30 * time.Second
	}
	if cfg.WebhookTimeout <= 0 {
		cfg.WebhookTimeout = 5 * time.Second
	}
	return &Worker{
		repo: repo, geo: geo, meter: meter, queue: queue, engine: engine,
		clock: clock, metrics: m, logger: logger, cfg: cfg,
		client: &http.Client{Timeout: cfg.WebhookTimeout},
		group:  group, name: name,
	}
}

// Run blocks until ctx is cancelled. The stream consumer is the foreground
// loop; the other loops stop with the context.
func (w *Worker) Run(ctx context.Context) error {
	w.logger.Info("worker starting", "group", w.group, "consumer", w.name)
	go w.loop(ctx, w.cfg.EvictInterval, "stale-driver-eviction", w.evictStaleDrivers)
	go w.loop(ctx, w.cfg.RetryInterval, "dispatch-retry", w.retrySearchingOrders)
	go w.loop(ctx, w.cfg.FlushInterval, "usage-flush", w.flushUsage)

	err := w.queue.Consume(ctx, w.group, w.name, w.handleEvent)
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func (w *Worker) loop(ctx context.Context, interval time.Duration, name string, fn func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			start := time.Now()
			fn(ctx)
			w.logger.Debug("worker pass complete", "job", name, "duration_ms", time.Since(start).Milliseconds())
		}
	}
}

func (w *Worker) tenants(ctx context.Context) []string {
	ids, err := w.repo.ListTenantIDs(ctx)
	if err != nil {
		w.logger.Error("list tenants failed", "err", err)
		return nil
	}
	return ids
}

func (w *Worker) evictStaleDrivers(ctx context.Context) {
	cutoff := w.clock.Now().Add(-w.cfg.StaleAfter)
	for _, tenantID := range w.tenants(ctx) {
		stale, err := w.geo.StaleDrivers(ctx, tenantID, cutoff)
		if err != nil {
			w.logger.Warn("stale driver scan failed", "tenant_id", tenantID, "err", err)
			continue
		}
		for _, driverID := range stale {
			driver, err := w.repo.GetDriver(ctx, tenantID, driverID)
			if err != nil {
				if errors.Is(err, core.ErrNotFound) {
					_ = w.geo.Remove(ctx, tenantID, driverID)
					continue
				}
				w.logger.Warn("load stale driver failed", "driver_id", driverID, "err", err)
				continue
			}
			if driver.Status == core.DriverBusy {
				// Never evict a driver mid-trip; completion releases them.
				continue
			}
			if err := w.repo.MarkDriverOffline(ctx, tenantID, driverID); err != nil {
				w.logger.Warn("mark driver offline failed", "driver_id", driverID, "err", err)
				continue
			}
			if err := w.geo.Remove(ctx, tenantID, driverID); err != nil {
				w.logger.Warn("remove driver from geo failed", "driver_id", driverID, "err", err)
			}
			w.metrics.StaleEvictions.Inc()
			ev := core.Event{
				ID: uuid.NewString(), Type: core.EventDriverOffline, TenantID: tenantID,
				DriverID: driverID, OccurredAt: w.clock.Now(),
				Payload: map[string]any{"driver_id": driverID, "reason": "heartbeat_timeout"},
			}
			_ = w.queue.Enqueue(ctx, ev)
			w.logger.Info("driver evicted", "tenant_id", tenantID, "driver_id", driverID)
		}
	}
}

func (w *Worker) retrySearchingOrders(ctx context.Context) {
	for _, tenantID := range w.tenants(ctx) {
		orders, err := w.repo.ListSearchingOrders(ctx, tenantID, w.cfg.MaxAttempts, 25)
		if err != nil {
			w.logger.Warn("searching order scan failed", "tenant_id", tenantID, "err", err)
			continue
		}
		for _, order := range orders {
			if _, _, err := w.engine.MatchExisting(ctx, tenantID, order.ID); err != nil {
				w.logger.Debug("dispatch retry failed", "order_id", order.ID, "err", err)
			}
		}
	}
}

func (w *Worker) flushUsage(ctx context.Context) {
	now := w.clock.Now()
	day := now.Format("2006-01-02")
	for _, tenantID := range w.tenants(ctx) {
		snapshot, err := w.meter.Snapshot(ctx, tenantID, day)
		if err != nil {
			w.logger.Warn("usage snapshot failed", "tenant_id", tenantID, "err", err)
			continue
		}
		if len(snapshot) == 0 {
			continue
		}
		if err := w.repo.UpsertUsage(ctx, tenantID, day, snapshot); err != nil {
			w.logger.Warn("usage flush failed", "tenant_id", tenantID, "err", err)
		}
	}
}

// handleEvent delivers webhooks for tenant events. It returns an error only for
// infrastructure failures worth retrying via the stream.
func (w *Worker) handleEvent(ctx context.Context, ev core.Event) error {
	switch ev.Type {
	case core.EventOrderCreated, core.EventOrderAssigned, core.EventOrderUpdated,
		core.EventDriverOffline:
	default:
		w.metrics.WorkerEvents.WithLabelValues("ignored").Inc()
		return nil
	}
	endpoints, err := w.repo.ListActiveWebhooks(ctx, ev.TenantID, ev.Type)
	if err != nil {
		w.metrics.WorkerEvents.WithLabelValues("error").Inc()
		return err
	}
	if len(endpoints) == 0 {
		w.metrics.WorkerEvents.WithLabelValues("no_subscribers").Inc()
		return nil
	}
	for _, endpoint := range endpoints {
		w.deliver(ctx, endpoint, ev)
	}
	w.metrics.WorkerEvents.WithLabelValues("ok").Inc()
	return nil
}

func (w *Worker) deliver(ctx context.Context, endpoint core.WebhookEndpoint, ev core.Event) {
	body, err := json.Marshal(ev)
	if err != nil {
		return
	}
	attempts := 0
	var lastErr string
	status := "failed"
	for attempts < 3 {
		attempts++
		if err := w.post(ctx, endpoint, body); err != nil {
			lastErr = err.Error()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempts) * 200 * time.Millisecond):
			}
			continue
		}
		status = "delivered"
		lastErr = ""
		break
	}
	if status == "delivered" {
		w.metrics.WebhookDeliveries.WithLabelValues("delivered").Inc()
	} else {
		w.metrics.WebhookDeliveries.WithLabelValues("failed").Inc()
	}
	rec := core.NotificationRecord{
		ID: uuid.NewString(), TenantID: endpoint.TenantID, EndpointID: endpoint.ID,
		EventType: ev.Type, Status: status, Attempts: attempts, LastError: lastErr,
		CreatedAt: w.clock.Now(),
	}
	if err := w.repo.RecordNotification(ctx, rec); err != nil {
		w.logger.Warn("record notification failed", "err", err)
	}
}

func (w *Worker) post(ctx context.Context, endpoint core.WebhookEndpoint, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, []byte(endpoint.Secret))
	mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Waypoint-Event", "webhook")
	req.Header.Set("X-Waypoint-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned %s", resp.Status)
	}
	return nil
}
