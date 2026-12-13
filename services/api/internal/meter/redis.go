// Package meter stores live usage counters in Redis.
package meter

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// Redis implements core.Meter with one hash per tenant per day.
type Redis struct {
	rdb *redis.Client
}

// New builds a Redis meter.
func New(rdb *redis.Client) *Redis { return &Redis{rdb: rdb} }

// Incr implements core.Meter.
func (m *Redis) Incr(ctx context.Context, tenantID string, metric core.UsageMetric, delta int64) error {
	key := core.UsageKey(tenantID, core.SystemClock{}.Now().Format("2006-01-02"))
	pipe := m.rdb.TxPipeline()
	pipe.HIncrBy(ctx, key, string(metric), delta)
	pipe.Expire(ctx, key, 40*24*time.Hour) // aggregates are durable in Postgres
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("usage incr: %w", err)
	}
	return nil
}

// Snapshot implements core.Meter.
func (m *Redis) Snapshot(ctx context.Context, tenantID, day string) (map[string]int64, error) {
	values, err := m.rdb.HGetAll(ctx, core.UsageKey(tenantID, day)).Result()
	if err != nil {
		return nil, fmt.Errorf("usage snapshot: %w", err)
	}
	out := make(map[string]int64, len(values))
	for k, v := range values {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			continue
		}
		out[k] = n
	}
	return out, nil
}
