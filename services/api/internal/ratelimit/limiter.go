// Package ratelimit implements per-tenant request throttling.
package ratelimit

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// Result describes a rate limit decision.
type Result struct {
	Allowed   bool
	Remaining int
	Reset     time.Duration
	Limit     int
}

// Limiter is the tenant rate limiter contract.
type Limiter interface {
	Allow(ctx context.Context, tenantID string, limit int) (Result, error)
}

const incrScript = `
local current = redis.call('incr', KEYS[1])
if current == 1 then
  redis.call('expire', KEYS[1], 90)
end
return current`

// Redis implements a fixed-window counter per tenant per minute.
type Redis struct {
	rdb   *redis.Client
	clock core.Clock
}

// NewRedis builds a Redis limiter.
func NewRedis(rdb *redis.Client, clock core.Clock) *Redis {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &Redis{rdb: rdb, clock: clock}
}

// Allow implements Limiter.
func (l *Redis) Allow(ctx context.Context, tenantID string, limit int) (Result, error) {
	now := l.clock.Now()
	window := now.Unix() / 60
	reset := time.Duration(60-now.Unix()%60) * time.Second
	if limit <= 0 {
		limit = 600
	}
	count, err := l.rdb.Eval(ctx, incrScript,
		[]string{core.RateLimitKey(tenantID, window)}).Int64()
	if err != nil {
		return Result{}, fmt.Errorf("rate limit: %w", err)
	}
	remaining := limit - int(count)
	if remaining < 0 {
		remaining = 0
	}
	return Result{Allowed: int(count) <= limit, Remaining: remaining, Reset: reset, Limit: limit}, nil
}

// Memory is a process-local limiter used by tests and single-replica demos.
type Memory struct {
	mu     sync.Mutex
	clock  core.Clock
	counts map[string]int
}

// NewMemory builds an in-memory limiter.
func NewMemory(clock core.Clock) *Memory {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &Memory{clock: clock, counts: map[string]int{}}
}

// Allow implements Limiter.
func (m *Memory) Allow(_ context.Context, tenantID string, limit int) (Result, error) {
	now := m.clock.Now()
	window := now.Unix() / 60
	key := fmt.Sprintf("%s:%d", tenantID, window)
	if limit <= 0 {
		limit = 600
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[key]++
	// Opportunistically drop old windows; the map stays tiny in practice.
	if len(m.counts) > 10000 {
		for k := range m.counts {
			if k != key {
				delete(m.counts, k)
			}
		}
	}
	count := m.counts[key]
	remaining := limit - count
	if remaining < 0 {
		remaining = 0
	}
	return Result{
		Allowed: count <= limit, Remaining: remaining, Limit: limit,
		Reset: time.Duration(60-now.Unix()%60) * time.Second,
	}, nil
}
