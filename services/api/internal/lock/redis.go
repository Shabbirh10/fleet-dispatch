// Package lock implements short-lived distributed locks on Redis.
package lock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

const releaseScript = `
if redis.call('get', KEYS[1]) == ARGV[1] then
  return redis.call('del', KEYS[1])
end
return 0`

// Redis implements core.Locker with SET NX PX + token-checked release.
type Redis struct {
	rdb *redis.Client
}

// New builds a Redis locker.
func New(rdb *redis.Client) *Redis { return &Redis{rdb: rdb} }

// Acquire implements core.Locker.
func (l *Redis) Acquire(ctx context.Context, key string, ttl time.Duration) (core.ReleaseFunc, bool, error) {
	token := randomToken()
	ok, err := l.rdb.SetNX(ctx, key, token, ttl).Result()
	if err != nil {
		return nil, false, fmt.Errorf("acquire lock %s: %w", key, err)
	}
	if !ok {
		return nil, false, nil
	}
	release := func(ctx context.Context) error {
		err := l.rdb.Eval(ctx, releaseScript, []string{key}, token).Err()
		if err != nil && err != redis.Nil {
			return fmt.Errorf("release lock %s: %w", key, err)
		}
		return nil
	}
	return release, true, nil
}

func randomToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is fatal for correctness; fall back to a
		// timestamp-derived token is not acceptable, so panic is preferable to
		// silently disabling token checks.
		panic("lock: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}
