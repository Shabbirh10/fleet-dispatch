// Package geo is the Redis-backed spatial index and heartbeat store.
package geo

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

const setAvailableScript = `
if redis.call('exists', KEYS[1]) == 1 then
  return redis.call('hset', KEYS[1], 'available', ARGV[1])
end
return 0`

// Index implements core.GeoIndex with Redis Geo + a heartbeat sorted set.
type Index struct {
	rdb   *redis.Client
	clock core.Clock
}

// New builds a Redis geo index.
func New(rdb *redis.Client, clock core.Clock) *Index {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &Index{rdb: rdb, clock: clock}
}

// Upsert implements core.GeoIndex atomically updating geo, state and heartbeat.
func (i *Index) Upsert(ctx context.Context, tenantID, driverID string, p core.Point, heading, speedMPS float64, available bool, at time.Time) error {
	if at.IsZero() {
		at = i.clock.Now()
	}
	avail := "0"
	if available {
		avail = "1"
	}
	pipe := i.rdb.TxPipeline()
	pipe.GeoAdd(ctx, core.GeoKey(tenantID), &redis.GeoLocation{
		Name: driverID, Longitude: p.Lng, Latitude: p.Lat,
	})
	pipe.HSet(ctx, core.DriverStateKey(tenantID, driverID), map[string]any{
		"lat": p.Lat, "lng": p.Lng, "heading": heading, "speed": speedMPS,
		"available": avail, "ping_ts": at.UnixMilli(),
	})
	pipe.ZAdd(ctx, core.HeartbeatKey(tenantID), redis.Z{
		Score: float64(at.UnixMilli()), Member: driverID,
	})
	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("geo upsert: %w", err)
	}
	return nil
}

// SetAvailable implements core.GeoIndex.
func (i *Index) SetAvailable(ctx context.Context, tenantID, driverID string, available bool) error {
	val := "0"
	if available {
		val = "1"
	}
	err := i.rdb.Eval(ctx, setAvailableScript, []string{core.DriverStateKey(tenantID, driverID)}, val).Err()
	if err != nil && err != redis.Nil {
		return fmt.Errorf("geo set available: %w", err)
	}
	return nil
}

// Remove implements core.GeoIndex.
func (i *Index) Remove(ctx context.Context, tenantID, driverID string) error {
	pipe := i.rdb.TxPipeline()
	pipe.ZRem(ctx, core.GeoKey(tenantID), driverID)
	pipe.ZRem(ctx, core.HeartbeatKey(tenantID), driverID)
	pipe.Del(ctx, core.DriverStateKey(tenantID, driverID))
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("geo remove: %w", err)
	}
	return nil
}

// Nearby implements core.GeoIndex with GEOSEARCH + a state pipeline.
func (i *Index) Nearby(ctx context.Context, tenantID string, center core.Point, radiusMeters float64, limit int) ([]core.Candidate, error) {
	if limit <= 0 {
		limit = 25
	}
	locations, err := i.rdb.GeoSearchLocation(ctx, core.GeoKey(tenantID), &redis.GeoSearchLocationQuery{
		GeoSearchQuery: redis.GeoSearchQuery{
			Longitude: center.Lng, Latitude: center.Lat,
			Radius: radiusMeters, RadiusUnit: "m", Sort: "ASC", Count: limit,
		},
		WithCoord: true, WithDist: true,
	}).Result()
	if err != nil {
		if err == redis.Nil {
			return []core.Candidate{}, nil
		}
		return nil, fmt.Errorf("geo search: %w", err)
	}
	if len(locations) == 0 {
		return []core.Candidate{}, nil
	}

	pipe := i.rdb.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, len(locations))
	for idx, loc := range locations {
		cmds[idx] = pipe.HGetAll(ctx, core.DriverStateKey(tenantID, loc.Name))
	}
	if _, err := pipe.Exec(ctx); err != nil && err != redis.Nil {
		return nil, fmt.Errorf("geo state pipeline: %w", err)
	}

	out := make([]core.Candidate, 0, len(locations))
	for idx, loc := range locations {
		state, err := cmds[idx].Result()
		if err != nil || len(state) == 0 {
			continue
		}
		c := core.Candidate{
			DriverID:       loc.Name,
			Point:          core.Point{Lat: loc.Latitude, Lng: loc.Longitude},
			DistanceMeters: loc.Dist,
			Available:      state["available"] == "1",
		}
		if lat, err := strconv.ParseFloat(state["lat"], 64); err == nil {
			c.Point.Lat = lat
		}
		if lng, err := strconv.ParseFloat(state["lng"], 64); err == nil {
			c.Point.Lng = lng
		}
		c.Heading, _ = strconv.ParseFloat(state["heading"], 64)
		c.SpeedMPS, _ = strconv.ParseFloat(state["speed"], 64)
		if ms, err := strconv.ParseInt(state["ping_ts"], 10, 64); err == nil {
			c.LastSeen = time.UnixMilli(ms).UTC()
		}
		out = append(out, c)
	}
	return out, nil
}

// StaleDrivers implements core.GeoIndex.
func (i *Index) StaleDrivers(ctx context.Context, tenantID string, cutoff time.Time) ([]string, error) {
	ids, err := i.rdb.ZRangeArgs(ctx, redis.ZRangeArgs{
		Key:     core.HeartbeatKey(tenantID),
		ByScore: true,
		Start:   "-inf",
		Stop:    strconv.FormatInt(cutoff.UnixMilli(), 10),
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("stale heartbeats: %w", err)
	}
	return ids, nil
}

// ActiveCount implements core.GeoIndex.
func (i *Index) ActiveCount(ctx context.Context, tenantID string, staleAfter time.Duration) (int64, error) {
	min := i.clock.Now().Add(-staleAfter).UnixMilli()
	n, err := i.rdb.ZCount(ctx, core.HeartbeatKey(tenantID),
		strconv.FormatInt(min, 10), "+inf").Result()
	if err != nil {
		return 0, fmt.Errorf("active count: %w", err)
	}
	return n, nil
}

// Health implements core.GeoIndex.
func (i *Index) Health(ctx context.Context) error {
	return i.rdb.Ping(ctx).Err()
}
