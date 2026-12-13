// Package wshub fans tenant-scoped live events out to WebSocket clients.
// Rooms are keyed by tenant; a client can additionally filter to one order.
// Role-based filtering prevents a driver from observing other drivers.
package wshub

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 70 * time.Second
	pingPeriod     = 25 * time.Second
	maxMessageSize = 4096
	sendBuffer     = 64
)

// Subscriber is the authenticated identity attached to a socket.
type Subscriber struct {
	TenantID string
	Role     core.Role
	DriverID string
	OrderID  string
}

type client struct {
	conn      *websocket.Conn
	sub       Subscriber
	send      chan []byte
	closeOnce sync.Once
}

func (c *client) closeSend() {
	c.closeOnce.Do(func() { close(c.send) })
}

func (c *client) matches(ev core.Event) bool {
	if ev.TenantID != c.sub.TenantID {
		return false
	}
	if c.sub.OrderID != "" && ev.OrderID != c.sub.OrderID {
		return false
	}
	if c.sub.Role == core.RoleDriver {
		driverID, _ := ev.Payload["driver_id"].(string)
		assigned, _ := ev.Payload["assigned_driver_id"].(string)
		if ev.DriverID != c.sub.DriverID && driverID != c.sub.DriverID && assigned != c.sub.DriverID {
			return false
		}
	}
	return true
}

type room struct {
	mu      sync.Mutex
	clients map[*client]struct{}
	cancel  func()
}

// Hub owns tenant rooms and their broker subscriptions.
type Hub struct {
	ctx     context.Context
	cancel  context.CancelFunc
	broker  core.Broker
	clock   core.Clock
	logger  *slog.Logger
	metrics *metrics.Metrics

	mu     sync.Mutex
	rooms  map[string]*room
	closed bool
}

// NewHub builds a hub. Call Close on shutdown.
func NewHub(broker core.Broker, clock core.Clock, logger *slog.Logger, m *metrics.Metrics) *Hub {
	if clock == nil {
		clock = core.SystemClock{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{
		ctx: ctx, cancel: cancel, broker: broker, clock: clock,
		logger: logger, metrics: m, rooms: map[string]*room{},
	}
}

// Serve runs the socket until it disconnects. The caller must have upgraded
// the connection and authenticated the subscriber.
func (h *Hub) Serve(conn *websocket.Conn, sub Subscriber) {
	c := &client{conn: conn, sub: sub, send: make(chan []byte, sendBuffer)}
	if err := h.join(c); err != nil {
		h.logger.Warn("websocket join rejected", "tenant_id", sub.TenantID, "err", err)
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "subscription unavailable"),
			time.Now().Add(writeWait))
		_ = conn.Close()
		return
	}
	h.metrics.ActiveWSConnections.Inc()
	defer h.metrics.ActiveWSConnections.Dec()

	conn.SetReadLimit(maxMessageSize)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	hello, _ := json.Marshal(envelope{
		Type: "hello", TenantID: sub.TenantID, OrderID: sub.OrderID,
		TS:   h.clock.Now(),
		Data: map[string]any{"role": sub.Role, "driver_id": sub.DriverID, "server_time": h.clock.Now()},
	})
	select {
	case c.send <- hello:
	default:
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.writePump(c)
	}()

	h.readPump(c)
	h.leave(c)
	c.closeSend()
	<-done
	_ = conn.Close()
}

func (h *Hub) join(c *client) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return context.Canceled
	}
	r, ok := h.rooms[c.sub.TenantID]
	if !ok {
		ch, cancel, err := h.broker.Subscribe(h.ctx, c.sub.TenantID)
		if err != nil {
			return err
		}
		r = &room{clients: map[*client]struct{}{}, cancel: cancel}
		h.rooms[c.sub.TenantID] = r
		go h.fanout(c.sub.TenantID, r, ch)
	}
	r.mu.Lock()
	r.clients[c] = struct{}{}
	r.mu.Unlock()
	return nil
}

func (h *Hub) leave(c *client) {
	h.mu.Lock()
	r := h.rooms[c.sub.TenantID]
	h.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.clients, c)
	r.mu.Unlock()
}

func (h *Hub) fanout(tenantID string, r *room, events <-chan core.Event) {
	for ev := range events {
		if ev.TenantID != tenantID {
			h.logger.Error("dropping cross-tenant ws event", "tenant_id", tenantID, "event_tenant", ev.TenantID)
			continue
		}
		msg, err := json.Marshal(envelope{
			Type: ev.Type, TenantID: ev.TenantID, OrderID: ev.OrderID,
			DriverID: ev.DriverID, Data: ev.Payload, TS: ev.OccurredAt,
		})
		if err != nil {
			continue
		}
		r.mu.Lock()
		for c := range r.clients {
			if !c.matches(ev) {
				continue
			}
			select {
			case c.send <- msg:
			default:
				// Slow consumer: drop and disconnect rather than block the room.
				_ = c.conn.Close()
			}
		}
		r.mu.Unlock()
	}
}

func (h *Hub) readPump(c *client) {
	for {
		if _, _, err := c.conn.ReadMessage(); err != nil {
			return
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	}
}

func (h *Hub) writePump(c *client) {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case msg, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			if err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				return
			}
		}
	}
}

// Close terminates every room subscription and socket.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	rooms := make([]*room, 0, len(h.rooms))
	for _, r := range h.rooms {
		rooms = append(rooms, r)
	}
	h.mu.Unlock()

	h.cancel()
	for _, r := range rooms {
		if r.cancel != nil {
			r.cancel()
		}
		r.mu.Lock()
		for c := range r.clients {
			_ = c.conn.Close()
		}
		r.mu.Unlock()
	}
}

type envelope struct {
	Type     string         `json:"type"`
	TenantID string         `json:"tenant_id"`
	OrderID  string         `json:"order_id,omitempty"`
	DriverID string         `json:"driver_id,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
	TS       time.Time      `json:"ts"`
}
