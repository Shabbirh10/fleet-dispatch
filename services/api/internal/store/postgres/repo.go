// Package postgres is the durable repository. Every tenant-owned read/write
// runs inside a transaction that sets app.tenant_id, so the RLS policies in
// migration 0001 are always enforced in addition to explicit tenant predicates.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// Repo implements core.Repository on PostgreSQL.
type Repo struct {
	pool  *pgxpool.Pool
	clock core.Clock
}

// New returns a repository backed by the given pool.
func New(pool *pgxpool.Pool, clock core.Clock) *Repo {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &Repo{pool: pool, clock: clock}
}

// withTenant runs fn in a transaction with RLS context set.
func (r *Repo) withTenant(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
			return fmt.Errorf("set tenant context: %w", err)
		}
		return fn(tx)
	})
}

func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return core.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return fmt.Errorf("%w: %s", core.ErrConflict, pgErr.ConstraintName)
		case "23503": // foreign_key_violation
			return fmt.Errorf("%w: %s", core.ErrValidation, pgErr.ConstraintName)
		case "23514": // check_violation
			return fmt.Errorf("%w: %s", core.ErrValidation, pgErr.ConstraintName)
		}
	}
	return err
}

// --- Tenants ---------------------------------------------------------------

// CreateTenant implements core.Repository. Platform provisioning is the only
// write with no tenant context; the RLS insert policy permits it.
func (r *Repo) CreateTenant(ctx context.Context, t core.Tenant) error {
	if t.CreatedAt.IsZero() {
		t.CreatedAt = r.clock.Now()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO tenants (id, slug, name, plan, rate_limit_per_min, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		t.ID, t.Slug, t.Name, t.Plan, t.RateLimitPerMin, t.Status, t.CreatedAt)
	return mapErr(err)
}

// GetTenant implements core.Repository.
func (r *Repo) GetTenant(ctx context.Context, tenantID string) (core.Tenant, error) {
	var t core.Tenant
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT id, slug, name, plan, rate_limit_per_min, status, created_at
			FROM tenants WHERE id = $1`, tenantID).
			Scan(&t.ID, &t.Slug, &t.Name, &t.Plan, &t.RateLimitPerMin, &t.Status, &t.CreatedAt)
	})
	return t, mapErr(err)
}

// ListTenantIDs implements core.Repository using a platform-scoped function.
func (r *Repo) ListTenantIDs(ctx context.Context) ([]string, error) {
	rows, err := r.pool.Query(ctx, "SELECT platform_list_tenant_ids()")
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, id)
	}
	return out, mapErr(rows.Err())
}

// --- API keys --------------------------------------------------------------

// CreateAPIKey implements core.Repository.
func (r *Repo) CreateAPIKey(ctx context.Context, k core.APIKey) error {
	if k.CreatedAt.IsZero() {
		k.CreatedAt = r.clock.Now()
	}
	err := r.withTenant(ctx, k.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO api_keys (id, tenant_id, name, key_prefix, key_hash, role, driver_id, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			k.ID, k.TenantID, k.Name, k.Prefix, k.Hash, k.Role, k.DriverID, k.CreatedAt)
		return err
	})
	return mapErr(err)
}

// LookupAPIKey implements core.Repository via a SECURITY DEFINER function.
func (r *Repo) LookupAPIKey(ctx context.Context, hash []byte) (core.APIKey, core.Tenant, error) {
	var (
		k       core.APIKey
		t       core.Tenant
		driver  *string
		revoked bool
	)
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT key_id, tenant_id, role, driver_id, revoked, name, prefix,
			       created_at, last_used_at, tenant_slug, tenant_status, rate_limit_per_min
			FROM lookup_api_key($1)`, hash).
			Scan(&k.ID, &k.TenantID, &k.Role, &driver, &revoked, &k.Name, &k.Prefix,
				&k.CreatedAt, &k.LastUsedAt, &t.Slug, &t.Status, &t.RateLimitPerMin)
	})
	if err != nil {
		return core.APIKey{}, core.Tenant{}, mapErr(err)
	}
	k.DriverID = driver
	k.Hash = hash
	if revoked {
		now := r.clock.Now()
		k.RevokedAt = &now
	}
	t.ID = k.TenantID
	return k, t, nil
}

// ListAPIKeys implements core.Repository.
func (r *Repo) ListAPIKeys(ctx context.Context, tenantID string) ([]core.APIKey, error) {
	out := []core.APIKey{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, tenant_id, name, key_prefix, key_hash, role, driver_id, created_at, last_used_at, revoked_at
			FROM api_keys WHERE tenant_id = $1 ORDER BY created_at`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k core.APIKey
			if err := rows.Scan(&k.ID, &k.TenantID, &k.Name, &k.Prefix, &k.Hash, &k.Role,
				&k.DriverID, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// RevokeAPIKey implements core.Repository.
func (r *Repo) RevokeAPIKey(ctx context.Context, tenantID, keyID string) (bool, error) {
	var revoked bool
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			UPDATE api_keys SET revoked_at = COALESCE(revoked_at, now())
			WHERE tenant_id = $1 AND id = $2
			RETURNING revoked_at IS NOT NULL`, tenantID, keyID).Scan(&revoked)
	})
	if err != nil {
		if errors.Is(mapErr(err), core.ErrNotFound) {
			return false, nil
		}
		return false, mapErr(err)
	}
	return revoked, nil
}

// TouchAPIKey implements core.Repository (cross-tenant by scoped function).
func (r *Repo) TouchAPIKey(ctx context.Context, keyID string) error {
	_, err := r.pool.Exec(ctx, "SELECT touch_api_key($1)", keyID)
	return mapErr(err)
}

// --- Drivers ---------------------------------------------------------------

const driverCols = `id, tenant_id, name, phone, vehicle_type, status, last_lat, last_lng,
	last_heading, last_speed_mps, last_ping_at, created_at, updated_at`

func scanDriver(row pgx.Row) (core.Driver, error) {
	var d core.Driver
	err := row.Scan(&d.ID, &d.TenantID, &d.Name, &d.Phone, &d.VehicleType, &d.Status,
		&d.LastLat, &d.LastLng, &d.LastHeading, &d.LastSpeedMPS, &d.LastPingAt,
		&d.CreatedAt, &d.UpdatedAt)
	return d, mapErr(err)
}

// CreateDriver implements core.Repository.
func (r *Repo) CreateDriver(ctx context.Context, d core.Driver) error {
	if d.CreatedAt.IsZero() {
		d.CreatedAt = r.clock.Now()
	}
	if d.Status == "" {
		d.Status = core.DriverOffline
	}
	err := r.withTenant(ctx, d.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO drivers (id, tenant_id, name, phone, vehicle_type, status, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`,
			d.ID, d.TenantID, d.Name, d.Phone, d.VehicleType, d.Status, d.CreatedAt)
		return err
	})
	return mapErr(err)
}

// GetDriver implements core.Repository.
func (r *Repo) GetDriver(ctx context.Context, tenantID, driverID string) (core.Driver, error) {
	var d core.Driver
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		d, err = scanDriver(tx.QueryRow(ctx,
			`SELECT `+driverCols+` FROM drivers WHERE tenant_id = $1 AND id = $2`, tenantID, driverID))
		return err
	})
	return d, mapErr(err)
}

// ListDrivers implements core.Repository.
func (r *Repo) ListDrivers(ctx context.Context, tenantID string, status core.DriverStatus) ([]core.Driver, error) {
	out := []core.Driver{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		q := `SELECT ` + driverCols + ` FROM drivers WHERE tenant_id = $1`
		args := []any{tenantID}
		if status != "" {
			q += ` AND status = $2`
			args = append(args, status)
		}
		q += ` ORDER BY id`
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDriver(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// UpsertDriverLocation records the fix in Postgres (source of truth) and
// appends the route history row. A fresh ping also revives an offline driver.
func (r *Repo) UpsertDriverLocation(ctx context.Context, tenantID, driverID string, ping core.LocationPing) (core.Driver, error) {
	var d core.Driver
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		d, err = scanDriver(tx.QueryRow(ctx, `
			UPDATE drivers SET
				last_lat = $3, last_lng = $4,
				last_location = ST_SetSRID(ST_MakePoint($4, $3), 4326)::geography,
				last_heading = $5, last_speed_mps = $6,
				last_ping_at = $7,
				status = CASE WHEN status = 'offline' THEN 'available' ELSE status END,
				updated_at = now()
			WHERE tenant_id = $1 AND id = $2
			RETURNING `+driverCols,
			tenantID, driverID, ping.Lat, ping.Lng, ping.Heading, ping.SpeedMPS, ping.Timestamp))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO driver_location_history
				(tenant_id, driver_id, lat, lng, heading, speed_mps, ping_ts, received_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			tenantID, driverID, ping.Lat, ping.Lng, ping.Heading, ping.SpeedMPS, ping.Timestamp, r.clock.Now())
		return err
	})
	return d, mapErr(err)
}

// MarkDriverOffline implements core.Repository. Busy drivers are protected:
// they must be released by their order to avoid losing an in-flight trip.
func (r *Repo) MarkDriverOffline(ctx context.Context, tenantID, driverID string) error {
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE drivers SET status = 'offline', updated_at = now()
			WHERE tenant_id = $1 AND id = $2 AND status <> 'busy'`, tenantID, driverID)
		return err
	})
	return mapErr(err)
}

// ReleaseDriver implements core.Repository.
func (r *Repo) ReleaseDriver(ctx context.Context, tenantID, driverID string, staleBefore time.Time) error {
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			UPDATE drivers SET
				status = CASE WHEN last_ping_at IS NOT NULL AND last_ping_at >= $3 THEN 'available' ELSE 'offline' END,
				updated_at = now()
			WHERE tenant_id = $1 AND id = $2 AND status = 'busy'`, tenantID, driverID, staleBefore)
		return err
	})
	return mapErr(err)
}

// CountDriversByStatus implements core.Repository.
func (r *Repo) CountDriversByStatus(ctx context.Context, tenantID string) (map[core.DriverStatus]int64, error) {
	out := map[core.DriverStatus]int64{}
	err := r.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`SELECT status, count(*) FROM drivers WHERE tenant_id = $1 GROUP BY status`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var status core.DriverStatus
			var n int64
			if err := rows.Scan(&status, &n); err != nil {
				return err
			}
			out[status] = n
		}
		return rows.Err()
	})
	return out, mapErr(err)
}

// Ping implements core.Repository.
func (r *Repo) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return r.pool.Ping(ctx)
}

// SchemaReady implements core.Repository.
func (r *Repo) SchemaReady(ctx context.Context) error {
	var ok bool
	if err := r.pool.QueryRow(ctx,
		"SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = '0001_init')").Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("schema not migrated")
	}
	return nil
}
