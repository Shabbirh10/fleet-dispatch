// Package app wires configuration, infrastructure adapters and HTTP/worker
// processes. It is shared by cmd/api, cmd/worker and cmd/seed.
package app

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/waypoint/fleet-dispatch/services/api/internal/auth"
	"github.com/waypoint/fleet-dispatch/services/api/internal/broker"
	"github.com/waypoint/fleet-dispatch/services/api/internal/config"
	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/dispatch"
	"github.com/waypoint/fleet-dispatch/services/api/internal/geo"
	"github.com/waypoint/fleet-dispatch/services/api/internal/httpapi"
	"github.com/waypoint/fleet-dispatch/services/api/internal/lock"
	"github.com/waypoint/fleet-dispatch/services/api/internal/meter"
	"github.com/waypoint/fleet-dispatch/services/api/internal/metrics"
	"github.com/waypoint/fleet-dispatch/services/api/internal/ratelimit"
	"github.com/waypoint/fleet-dispatch/services/api/internal/service"
	"github.com/waypoint/fleet-dispatch/services/api/internal/store/migrations"
	"github.com/waypoint/fleet-dispatch/services/api/internal/store/postgres"
	"github.com/waypoint/fleet-dispatch/services/api/internal/worker"
	"github.com/waypoint/fleet-dispatch/services/api/internal/wshub"
)

// App holds every long-lived dependency.
type App struct {
	Cfg     config.Config
	Logger  *slog.Logger
	Metrics *metrics.Metrics
	Pool    *pgxpool.Pool
	Redis   *redis.Client
	Repo    *postgres.Repo
	Geo     *geo.Index
	Engine  *dispatch.Engine
	Tenants *service.TenantService
	Fleet   *service.FleetService
	Usage   *service.UsageService
	Hub     *wshub.Hub
	Router  http.Handler
	Worker  *worker.Worker
}

// Build connects to Postgres/Redis, applies migrations when enabled, and wires
// services and the router. It does not start listening.
func Build(ctx context.Context, cfg config.Config, logger *slog.Logger) (*App, error) {
	m := metrics.New(cfg.ServiceName, cfg.Version, cfg.Env)

	pool, err := connectDB(ctx, cfg, logger)
	if err != nil {
		return nil, err
	}

	rdb, err := connectRedis(ctx, cfg)
	if err != nil {
		pool.Close()
		return nil, err
	}

	if cfg.AutoMigrate {
		if err := migrations.Run(ctx, pool, logger); err != nil {
			pool.Close()
			_ = rdb.Close()
			return nil, fmt.Errorf("run migrations: %w", err)
		}
	}

	clock := core.SystemClock{}
	repo := postgres.New(pool, clock)
	geoIndex := geo.New(rdb, clock)
	locker := lock.New(rdb)
	messageBroker := broker.New(rdb, logger)
	usageMeter := meter.New(rdb)

	engine := dispatch.NewEngine(repo, geoIndex, locker, messageBroker, messageBroker,
		usageMeter, m, clock, logger, dispatch.Config{
			RadiusMeters:   cfg.DispatchRadiusMeters,
			MaxCandidates:  cfg.DispatchMaxCandidates,
			StaleAfter:     cfg.DriverStaleAfter,
			LockTTL:        cfg.LockTTL,
			MaxAttempts:    cfg.MaxDispatchAttempts,
			BaseFareCents:  cfg.BaseFareCents,
			PerKMCents:     cfg.PerKMCents,
			PerMinuteCents: cfg.PerMinuteCents,
		})

	tenants := service.NewTenantService(repo, clock, cfg, logger)
	fleet := service.NewFleetService(repo, geoIndex, messageBroker, usageMeter, clock, cfg, logger)
	usage := service.NewUsageService(repo, geoIndex, usageMeter, clock, cfg)
	hub := wshub.NewHub(messageBroker, clock, logger, m)
	authenticator := auth.NewService(repo, cfg.JWTSecret, clock)
	limiter := ratelimit.NewRedis(rdb, clock)

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "worker"
	}
	wrk := worker.New(repo, geoIndex, usageMeter, messageBroker, engine, clock, m, logger, worker.Config{
		StaleAfter:  cfg.DriverStaleAfter,
		MaxAttempts: cfg.MaxDispatchAttempts,
	}, cfg.WorkerGroup, fmt.Sprintf("%s-%d", hostname, os.Getpid()))

	readiness := func(ctx context.Context) error {
		if err := repo.Ping(ctx); err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		if err := repo.SchemaReady(ctx); err != nil {
			return fmt.Errorf("postgres schema: %w", err)
		}
		if err := geoIndex.Health(ctx); err != nil {
			return fmt.Errorf("redis: %w", err)
		}
		return nil
	}

	router := httpapi.NewRouter(httpapi.Deps{
		Config: cfg, Logger: logger, Metrics: m, Auth: authenticator,
		Limiter: limiter, Engine: engine, Tenants: tenants, Fleet: fleet,
		Usage: usage, Hub: hub, Readiness: readiness,
	})

	return &App{
		Cfg: cfg, Logger: logger, Metrics: m, Pool: pool, Redis: rdb, Repo: repo,
		Geo: geoIndex, Engine: engine, Tenants: tenants, Fleet: fleet, Usage: usage,
		Hub: hub, Worker: wrk, Router: router,
	}, nil
}

// Close tears down background subscriptions and connections.
func (a *App) Close() {
	if a.Hub != nil {
		a.Hub.Close()
	}
	if a.Pool != nil {
		a.Pool.Close()
	}
	if a.Redis != nil {
		_ = a.Redis.Close()
	}
}

// RunWorker runs the background loops until ctx is cancelled.
func (a *App) RunWorker(ctx context.Context) error {
	return a.Worker.Run(ctx)
}

func connectDB(ctx context.Context, cfg config.Config, logger *slog.Logger) (*pgxpool.Pool, error) {
	pgxCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	pgxCfg.MaxConns = cfg.DBMaxConns
	pgxCfg.MinConns = 1
	pgxCfg.MaxConnLifetime = time.Hour
	pgxCfg.MaxConnIdleTime = 15 * time.Minute
	pgxCfg.HealthCheckPeriod = 30 * time.Second

	pool, err := pgxpool.NewWithConfig(context.Background(), pgxCfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	var lastErr error
	for attempt := 1; attempt <= 30; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		lastErr = pool.Ping(pingCtx)
		cancel()
		if lastErr == nil {
			return pool, nil
		}
		if ctx.Err() != nil {
			pool.Close()
			return nil, ctx.Err()
		}
		logger.Warn("waiting for postgres", "attempt", attempt, "err", lastErr)
		time.Sleep(time.Second)
	}
	pool.Close()
	return nil, fmt.Errorf("postgres unreachable: %w", lastErr)
}

func connectRedis(ctx context.Context, cfg config.Config) (*redis.Client, error) {
	var opts *redis.Options
	if strings.HasPrefix(cfg.RedisAddr, "redis://") || strings.HasPrefix(cfg.RedisAddr, "rediss://") {
		parsed, err := redis.ParseURL(cfg.RedisAddr)
		if err != nil {
			return nil, fmt.Errorf("parse REDIS_ADDR: %w", err)
		}
		opts = parsed
	} else {
		opts = &redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPassword, DB: cfg.RedisDB}
		if cfg.RedisTLS {
			opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
	}
	client := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return client, nil
}
