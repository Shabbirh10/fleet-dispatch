package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

const orderCols = `id, tenant_id, external_ref, customer_name, customer_phone, status,
	pickup_lat, pickup_lng, dropoff_lat, dropoff_lng, pickup_address, dropoff_address,
	distance_meters, eta_seconds, surge_multiplier::float8, fare_cents, assigned_driver_id,
	idempotency_key, dispatch_attempts, version, cancel_reason,
	created_at, updated_at, assigned_at, picked_up_at, completed_at, cancelled_at`

func scanOrder(row pgx.Row) (core.Order, error) {
	var o core.Order
	err := row.Scan(&o.ID, &o.TenantID, &o.ExternalRef, &o.CustomerName, &o.CustomerPhone, &o.Status,
		&o.Pickup.Lat, &o.Pickup.Lng, &o.Dropoff.Lat, &o.Dropoff.Lng,
		&o.PickupAddress, &o.DropoffAddress, &o.DistanceMeters, &o.ETASeconds,
		&o.SurgeMultiplier, &o.FareCents, &o.AssignedDriverID, &o.IdempotencyKey,
		&o.DispatchAttempts, &o.Version, &o.CancelReason,
		&o.CreatedAt, &o.UpdatedAt, &o.AssignedAt, &o.PickedUpAt, &o.CompletedAt, &o.CancelledAt)
	return o, mapErr(err)
}

// CreateOrder implements core.Repository.
func (r *Repo) CreateOrder(ctx context.Context, o core.Order) error {
	if o.CreatedAt.IsZero() {
		o.CreatedAt = r.clock.Now()
	}
	args := pgx.NamedArgs{
		"id": o.ID, "tenant_id": o.TenantID, "external_ref": o.ExternalRef,
		"customer_name": o.CustomerName, "customer_phone": o.CustomerPhone,
		"status": o.Status, "pickup_lat": o.Pickup.Lat, "pickup_lng": o.Pickup.Lng,
		"dropoff_lat": o.Dropoff.Lat, "dropoff_lng": o.Dropoff.Lng,
		"pickup_address": o.PickupAddress, "dropoff_address": o.DropoffAddress,
		"distance_meters": o.DistanceMeters, "eta_seconds": o.ETASeconds,
		"surge_multiplier": o.SurgeMultiplier, "fare_cents": o.FareCents,
		"assigned_driver_id": o.AssignedDriverID, "idempotency_key": o.IdempotencyKey,
		"dispatch_attempts": o.DispatchAttempts, "version": o.Version,
		"created_at": o.CreatedAt, "updated_at": o.CreatedAt,
	}
	err := r.withTenant(ctx, o.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO orders (
				id, tenant_id, external_ref, customer_name, customer_phone, status,
				pickup_lat, pickup_lng, dropoff_lat, dropoff_lng,
				pickup, dropoff, pickup_address, dropoff_address,
				distance_meters, eta_seconds, surge_multiplier, fare_cents,
				assigned_driver_id, idempotency_key, dispatch_attempts, version,
				created_at, updated_at
			) VALUES (
				@id, @tenant_id, @external_ref, @customer_name, @customer_phone, @status,
				@pickup_lat, @pickup_lng, @dropoff_lat, @dropoff_lng,
				ST_SetSRID(ST_MakePoint(@pickup_lng, @pickup_lat), 4326)::geography,
				ST_SetSRID(ST_MakePoint(@dropoff_lng, @dropoff_lat), 4326)::geography,
				@pickup_address, @dropoff_address,
				@distance_meters, @eta_seconds, @surge_multiplier, @fare_cents,
				@assigned_driver_id, @idempotency_key, @dispatch_attempts, @version,
				@created_at, @updated_at
			)`, args)
		return err
	})
	return mapErr(err)
}

// GetOrder implements core.Repository.
func (r *Repo) GetOrder(ctx context.Context, tenantID, orderID string) (core.Order, error) {
	var o core.Order
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		o, err = scanOrder(tx.QueryRow(ctx,
			`SELECT `+orderCols+` FROM orders WHERE tenant_id = $1 AND id = $2`, tenantID, orderID))
		return err
	})
	return o, mapErr(err)
}

// FindOrderByIdempotencyKey implements core.Repository.
func (r *Repo) FindOrderByIdempotencyKey(ctx context.Context, tenantID, idem string) (core.Order, bool, error) {
	if idem == "" {
		return core.Order{}, false, nil
	}
	var o core.Order
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		o, err = scanOrder(tx.QueryRow(ctx,
			`SELECT `+orderCols+` FROM orders WHERE tenant_id = $1 AND idempotency_key = $2`,
			tenantID, idem))
		return err
	})
	if err != nil {
		if err == core.ErrNotFound {
			return core.Order{}, false, nil
		}
		return core.Order{}, false, mapErr(err)
	}
	return o, true, nil
}

// ListOrders implements core.Repository.
func (r *Repo) ListOrders(ctx context.Context, tenantID string, f core.OrderFilter) ([]core.Order, error) {
	out := []core.Order{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		q := `SELECT ` + orderCols + ` FROM orders WHERE tenant_id = $1`
		args := []any{tenantID}
		if f.Status != "" {
			args = append(args, f.Status)
			q += fmt.Sprintf(` AND status = $%d`, len(args))
		}
		if f.DriverID != "" {
			args = append(args, f.DriverID)
			q += fmt.Sprintf(` AND assigned_driver_id = $%d`, len(args))
		}
		q += ` ORDER BY created_at DESC`
		limit := f.Limit
		if limit <= 0 || limit > 200 {
			limit = 100
		}
		args = append(args, limit)
		q += fmt.Sprintf(` LIMIT $%d`, len(args))
		if f.Offset > 0 {
			args = append(args, f.Offset)
			q += fmt.Sprintf(` OFFSET $%d`, len(args))
		}
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			o, err := scanOrder(rows)
			if err != nil {
				return err
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// ListSearchingOrders implements core.Repository.
func (r *Repo) ListSearchingOrders(ctx context.Context, tenantID string, maxAttempts, limit int) ([]core.Order, error) {
	out := []core.Order{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT `+orderCols+` FROM orders
			WHERE tenant_id = $1 AND status = 'SEARCHING' AND dispatch_attempts < $2
			ORDER BY created_at LIMIT $3`, tenantID, maxAttempts, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			o, err := scanOrder(rows)
			if err != nil {
				return err
			}
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// IncrementDispatchAttempts implements core.Repository.
func (r *Repo) IncrementDispatchAttempts(ctx context.Context, tenantID, orderID string) (int, error) {
	var attempts int
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			UPDATE orders SET dispatch_attempts = dispatch_attempts + 1
			WHERE tenant_id = $1 AND id = $2
			RETURNING dispatch_attempts`, tenantID, orderID).Scan(&attempts)
	})
	return attempts, mapErr(err)
}

// AssignOrder atomically claims a driver and assigns the order. The driver
// update and the order CAS share one transaction: if the order was already
// claimed elsewhere, the driver claim is rolled back.
func (r *Repo) AssignOrder(ctx context.Context, tenantID, orderID, driverID string, q core.DispatchQuote) (core.Order, bool, error) {
	var (
		order    core.Order
		assigned bool
	)
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE drivers SET status = 'busy', updated_at = now()
			WHERE tenant_id = $1 AND id = $2 AND status = 'available'`, tenantID, driverID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // driver taken; caller tries the next candidate
		}
		order, err = scanOrder(tx.QueryRow(ctx, `
			UPDATE orders SET
				status = 'ASSIGNED', assigned_driver_id = $3,
				distance_meters = $4, eta_seconds = $5, surge_multiplier = $6,
				fare_cents = $7, assigned_at = now(), updated_at = now(),
				version = version + 1
			WHERE tenant_id = $1 AND id = $2 AND status = 'SEARCHING'
			RETURNING `+orderCols,
			tenantID, orderID, driverID, q.TripDistanceMeters, q.ETASeconds, q.SurgeMultiplier, q.FareCents))
		if err != nil {
			if errors.Is(err, core.ErrNotFound) {
				return nil // order claimed/cancelled: roll back the driver claim
			}
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO order_events
				(id, tenant_id, order_id, from_status, to_status, actor_role, actor_id, metadata)
			VALUES (gen_random_uuid(), $1, $2, 'SEARCHING', 'ASSIGNED', 'dispatcher', 'dispatch-engine', $3)`,
			tenantID, orderID, map[string]any{"driver_id": driverID, "eta_seconds": q.ETASeconds}); err != nil {
			return err
		}
		assigned = true
		return nil
	})
	if err != nil {
		return core.Order{}, false, mapErr(err)
	}
	return order, assigned, nil
}

// TransitionOrder implements the compare-and-set transition + audit insert.
func (r *Repo) TransitionOrder(ctx context.Context, tenantID, orderID string, from, to core.OrderStatus, actor core.Actor, reason string) (core.Order, bool, error) {
	var (
		order   core.Order
		changed bool
	)
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		order, err = scanOrder(tx.QueryRow(ctx, `
			UPDATE orders SET
				status = $4,
				updated_at = now(),
				version = version + 1,
				picked_up_at = CASE WHEN $4 = 'PICKED_UP' THEN now() ELSE picked_up_at END,
				completed_at = CASE WHEN $4 = 'COMPLETED' THEN now() ELSE completed_at END,
				cancelled_at = CASE WHEN $4 = 'CANCELLED' THEN now() ELSE cancelled_at END,
				cancel_reason = CASE WHEN $4 = 'CANCELLED' THEN $5 ELSE cancel_reason END
			WHERE tenant_id = $1 AND id = $2 AND status = $3
			RETURNING `+orderCols,
			tenantID, orderID, from, to, reason))
		if err != nil {
			if errors.Is(err, core.ErrNotFound) {
				return nil
			}
			return err
		}
		changed = true
		if (to == core.OrderCompleted || to == core.OrderCancelled) && order.AssignedDriverID != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE drivers SET status = 'available', updated_at = now()
				WHERE tenant_id = $1 AND id = $2 AND status = 'busy'`,
				tenantID, *order.AssignedDriverID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO order_events
				(id, tenant_id, order_id, from_status, to_status, actor_role, actor_id, metadata)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7)`,
			tenantID, orderID, from, to, actor.Role, actor.ID, map[string]any{"reason": reason})
		return err
	})
	if err != nil {
		return core.Order{}, false, mapErr(err)
	}
	return order, changed, nil
}

// ListOrderEvents implements core.Repository.
func (r *Repo) ListOrderEvents(ctx context.Context, tenantID, orderID string) ([]core.OrderEvent, error) {
	out := []core.OrderEvent{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, order_id, from_status, to_status, actor_role, actor_id, metadata, created_at
			FROM order_events WHERE tenant_id = $1 AND order_id = $2 ORDER BY seq`, tenantID, orderID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e core.OrderEvent
			if err := rows.Scan(&e.ID, &e.TenantID, &e.OrderID, &e.FromStatus, &e.ToStatus,
				&e.ActorRole, &e.ActorID, &e.Metadata, &e.CreatedAt); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// ListRoute implements core.Repository: GPS history for the assigned driver
// since the order was created.
func (r *Repo) ListRoute(ctx context.Context, tenantID, orderID string) ([]core.RoutePoint, error) {
	out := []core.RoutePoint{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT h.lat, h.lng, h.heading, h.speed_mps, h.ping_ts
			FROM orders o
			JOIN driver_location_history h
			  ON h.tenant_id = o.tenant_id AND h.driver_id = o.assigned_driver_id
			WHERE o.tenant_id = $1 AND o.id = $2 AND h.ping_ts >= o.created_at
			ORDER BY h.ping_ts
			LIMIT 5000`, tenantID, orderID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p core.RoutePoint
			if err := rows.Scan(&p.Lat, &p.Lng, &p.Heading, &p.SpeedMPS, &p.Timestamp); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// CountOrdersNear implements core.Repository with PostGIS.
func (r *Repo) CountOrdersNear(ctx context.Context, tenantID string, p core.Point, radiusMeters float64, statuses []core.OrderStatus) (int, error) {
	statusStrings := make([]string, len(statuses))
	for i, s := range statuses {
		statusStrings[i] = string(s)
	}
	var count int
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT count(*) FROM orders
			WHERE tenant_id = $1
			  AND status = ANY($2)
			  AND ST_DWithin(pickup, ST_SetSRID(ST_MakePoint($4, $3), 4326)::geography, $5)`,
			tenantID, statusStrings, p.Lat, p.Lng, radiusMeters).Scan(&count)
	})
	return count, mapErr(err)
}
