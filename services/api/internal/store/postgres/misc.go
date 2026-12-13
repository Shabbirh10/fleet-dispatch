package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// UpsertUsage implements core.Repository. Quantities are cumulative for the
// day, so a later (larger) snapshot wins; stale snapshots never reduce a bill.
func (r *Repo) UpsertUsage(ctx context.Context, tenantID, day string, metrics map[string]int64) error {
	if len(metrics) == 0 {
		return nil
	}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		for metric, quantity := range metrics {
			if _, err := tx.Exec(ctx, `
				INSERT INTO usage_daily (tenant_id, day, metric, quantity, updated_at)
				VALUES ($1, $2::date, $3, $4, now())
				ON CONFLICT (tenant_id, day, metric) DO UPDATE
				SET quantity = GREATEST(usage_daily.quantity, EXCLUDED.quantity),
				    updated_at = now()`,
				tenantID, day, metric, quantity); err != nil {
				return err
			}
		}
		return nil
	})
	return mapErr(err)
}

// GetUsage implements core.Repository.
func (r *Repo) GetUsage(ctx context.Context, tenantID, day string) (map[string]int64, error) {
	out := map[string]int64{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT metric, quantity FROM usage_daily WHERE tenant_id = $1 AND day = $2::date`,
			tenantID, day)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var metric string
			var quantity int64
			if err := rows.Scan(&metric, &quantity); err != nil {
				return err
			}
			out[metric] = quantity
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// CreateWebhook implements core.Repository.
func (r *Repo) CreateWebhook(ctx context.Context, w core.WebhookEndpoint) error {
	err := r.withTenant(ctx, w.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO webhook_endpoints (id, tenant_id, url, secret, events, active, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			w.ID, w.TenantID, w.URL, w.Secret, w.Events, w.Active, w.CreatedAt)
		return err
	})
	return mapErr(err)
}

// ListWebhooks implements core.Repository.
func (r *Repo) ListWebhooks(ctx context.Context, tenantID string) ([]core.WebhookEndpoint, error) {
	out := []core.WebhookEndpoint{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, url, secret, events, active, created_at
			FROM webhook_endpoints WHERE tenant_id = $1 ORDER BY created_at`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w core.WebhookEndpoint
			if err := rows.Scan(&w.ID, &w.TenantID, &w.URL, &w.Secret, &w.Events, &w.Active, &w.CreatedAt); err != nil {
				return err
			}
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// ListActiveWebhooks implements core.Repository.
func (r *Repo) ListActiveWebhooks(ctx context.Context, tenantID, eventType string) ([]core.WebhookEndpoint, error) {
	out := []core.WebhookEndpoint{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, url, secret, events, active, created_at
			FROM webhook_endpoints
			WHERE tenant_id = $1 AND active
			  AND (cardinality(events) = 0 OR $2 = ANY(events) OR '*' = ANY(events))
			ORDER BY created_at`, tenantID, eventType)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w core.WebhookEndpoint
			if err := rows.Scan(&w.ID, &w.TenantID, &w.URL, &w.Secret, &w.Events, &w.Active, &w.CreatedAt); err != nil {
				return err
			}
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// RecordNotification implements core.Repository.
func (r *Repo) RecordNotification(ctx context.Context, n core.NotificationRecord) error {
	err := r.withTenant(ctx, n.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO notification_log
				(id, tenant_id, endpoint_id, event_type, status, attempts, last_error, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			n.ID, n.TenantID, n.EndpointID, n.EventType, n.Status, n.Attempts, n.LastError, n.CreatedAt)
		return err
	})
	return mapErr(err)
}
