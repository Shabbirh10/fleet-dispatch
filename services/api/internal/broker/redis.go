// Package broker provides live Pub/Sub fanout and a durable Redis Streams task
// queue.
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

const (
	taskStream = "waypoint:stream:events"
	taskGroup  = "waypoint-workers"
)

// Redis implements core.Broker and core.TaskQueue.
type Redis struct {
	rdb    *redis.Client
	logger *slog.Logger
}

// New builds a Redis broker/queue.
func New(rdb *redis.Client, logger *slog.Logger) *Redis {
	if logger == nil {
		logger = slog.Default()
	}
	return &Redis{rdb: rdb, logger: logger}
}

// Publish implements core.Broker.
func (b *Redis) Publish(ctx context.Context, tenantID string, ev core.Event) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}
	if err := b.rdb.Publish(ctx, core.LiveChannel(tenantID), payload).Err(); err != nil {
		return fmt.Errorf("publish live event: %w", err)
	}
	return nil
}

// Subscribe implements core.Broker.
func (b *Redis) Subscribe(ctx context.Context, tenantID string) (<-chan core.Event, func(), error) {
	pubsub := b.rdb.Subscribe(ctx, core.LiveChannel(tenantID))
	// Force the subscription to be established before returning, so callers do
	// not miss events published immediately after connecting a WebSocket.
	if _, err := pubsub.Receive(ctx); err != nil {
		_ = pubsub.Close()
		return nil, nil, fmt.Errorf("subscribe: %w", err)
	}
	out := make(chan core.Event, 256)
	go func() {
		defer close(out)
		for msg := range pubsub.Channel() {
			var ev core.Event
			if err := json.Unmarshal([]byte(msg.Payload), &ev); err != nil {
				b.logger.Warn("discarding malformed live event", "err", err)
				continue
			}
			if ev.TenantID != tenantID {
				// Defence in depth: never fan a foreign tenant's event out.
				b.logger.Error("tenant mismatch on live channel", "expected", tenantID, "got", ev.TenantID)
				continue
			}
			select {
			case out <- ev:
			default: // slow consumer: drop rather than block Pub/Sub delivery
			}
		}
	}()
	var once sync.Once
	cancel := func() { once.Do(func() { _ = pubsub.Close() }) }
	return out, cancel, nil
}

// Enqueue implements core.TaskQueue.
func (b *Redis) Enqueue(ctx context.Context, ev core.Event) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("marshal task: %w", err)
	}
	if err := b.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: taskStream,
		MaxLen: 100000,
		Approx: true,
		Values: map[string]any{"event": string(payload)},
	}).Err(); err != nil {
		return fmt.Errorf("enqueue task: %w", err)
	}
	return nil
}

// Consume implements core.TaskQueue with a consumer group. Failed handlers are
// not acked; the pending-entry reclaim loop retries them after a minute.
func (b *Redis) Consume(ctx context.Context, group, consumer string, handler func(context.Context, core.Event) error) error {
	if group == "" {
		group = taskGroup
	}
	if consumer == "" {
		consumer = "worker-1"
	}
	if err := b.ensureGroup(ctx, group); err != nil {
		return err
	}

	reclaim := time.NewTicker(30 * time.Second)
	defer reclaim.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-reclaim.C:
			b.reclaim(ctx, group, consumer, handler)
		default:
		}

		streams, err := b.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group: group, Consumer: consumer,
			Streams: []string{taskStream, ">"},
			Count:   50,
			Block:   2 * time.Second,
		}).Result()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				continue
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.logger.Error("stream read failed", "err", err)
			time.Sleep(time.Second)
			continue
		}
		for _, stream := range streams {
			for _, msg := range stream.Messages {
				b.handle(ctx, group, msg, handler)
			}
		}
	}
}

func (b *Redis) ensureGroup(ctx context.Context, group string) error {
	err := b.rdb.XGroupCreateMkStream(ctx, taskStream, group, "0").Err()
	if err != nil && !isBusyGroup(err) {
		return fmt.Errorf("ensure consumer group: %w", err)
	}
	return nil
}

func isBusyGroup(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "BUSYGROUP")
}

func (b *Redis) handle(ctx context.Context, group string, msg redis.XMessage, handler func(context.Context, core.Event) error) {
	raw, _ := msg.Values["event"].(string)
	var ev core.Event
	if raw == "" || json.Unmarshal([]byte(raw), &ev) != nil {
		b.logger.Warn("discarding malformed stream message", "id", msg.ID)
		_ = b.rdb.XAck(ctx, taskStream, group, msg.ID).Err()
		return
	}
	if err := handler(ctx, ev); err != nil {
		b.logger.Error("stream handler failed; leaving pending", "id", msg.ID, "type", ev.Type, "err", err)
		return
	}
	if err := b.rdb.XAck(ctx, taskStream, group, msg.ID).Err(); err != nil {
		b.logger.Warn("stream ack failed", "id", msg.ID, "err", err)
	}
}

func (b *Redis) reclaim(ctx context.Context, group, consumer string, handler func(context.Context, core.Event) error) {
	msgs, _, err := b.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: taskStream, Group: group, Consumer: consumer,
		MinIdle: time.Minute, Start: "0-0", Count: 50,
	}).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		b.logger.Warn("pending reclaim failed", "err", err)
		return
	}
	for _, msg := range msgs {
		b.handle(ctx, group, msg, handler)
	}
}
