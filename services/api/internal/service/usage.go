package service

import (
	"context"
	"fmt"
	"time"

	"github.com/waypoint/fleet-dispatch/services/api/internal/config"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// UsageService merges durable usage snapshots with live Redis counters.
type UsageService struct {
	repo  core.Repository
	geo   core.GeoIndex
	meter core.Meter
	clock core.Clock
	cfg   config.Config
}

// NewUsageService constructs the usage/billing read model.
func NewUsageService(repo core.Repository, geo core.GeoIndex, meter core.Meter, clock core.Clock, cfg config.Config) *UsageService {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &UsageService{repo: repo, geo: geo, meter: meter, clock: clock, cfg: cfg}
}

// Summary returns the metering summary for a UTC day (default today).
func (s *UsageService) Summary(ctx context.Context, tenantID, day string) (core.UsageSummary, error) {
	if day == "" {
		day = s.clock.Now().Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return core.UsageSummary{}, fmt.Errorf("%w: day must be YYYY-MM-DD", core.ErrValidation)
	}

	persisted, err := s.repo.GetUsage(ctx, tenantID, day)
	if err != nil {
		return core.UsageSummary{}, err
	}
	live, err := s.meter.Snapshot(ctx, tenantID, day)
	if err != nil {
		return core.UsageSummary{}, err
	}
	metrics := map[string]int64{}
	for k, v := range persisted {
		metrics[k] = v
	}
	for k, v := range live {
		// Redis is authoritative during the day; Postgres is the fallback if
		// Redis data was lost or has not been flushed yet.
		if v > metrics[k] {
			metrics[k] = v
		}
	}
	for _, m := range []core.UsageMetric{core.UsageDispatches, core.UsageLocationPings, core.UsageOrdersCreated, core.UsageOrdersCompleted} {
		if _, ok := metrics[string(m)]; !ok {
			metrics[string(m)] = 0
		}
	}

	activeDrivers, err := s.geo.ActiveCount(ctx, tenantID, s.cfg.DriverStaleAfter)
	if err != nil {
		return core.UsageSummary{}, err
	}
	metrics["active_drivers"] = activeDrivers

	base, perKM, perMin, perDispatch, perPing := s.cfg.Pricing()
	estimated := metrics[string(core.UsageDispatches)]*perDispatch + metrics[string(core.UsageLocationPings)]*perPing

	return core.UsageSummary{
		TenantID:      tenantID,
		Day:           day,
		Metrics:       metrics,
		ActiveDrivers: activeDrivers,
		Pricing: core.UsagePricing{
			BaseFareCents: base, PerKMCents: perKM, PerMinCents: perMin,
			PerDispatchCents: perDispatch, PerPingCents: perPing,
		},
		EstimatedCents: estimated,
	}, nil
}
