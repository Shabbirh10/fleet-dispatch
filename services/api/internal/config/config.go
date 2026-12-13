// Package config loads and validates typed application configuration from the
// environment. Secrets are never defaulted; the process fails fast instead.
package config

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the complete runtime configuration.
type Config struct {
	Env             string
	ServiceName     string
	Version         string
	HTTPAddr        string
	ShutdownTimeout time.Duration
	LogLevel        string
	CORSOrigins     []string

	DatabaseURL string
	DBMaxConns  int32

	RedisAddr     string
	RedisPassword string
	RedisDB       int
	RedisTLS      bool

	JWTSecret      string
	BootstrapToken string
	AutoMigrate    bool

	WorkerEnabled bool
	WorkerGroup   string

	DispatchRadiusMeters   float64
	DispatchMaxCandidates  int
	MaxDispatchAttempts    int
	DriverStaleAfter       time.Duration
	MaxPingAge             time.Duration
	MaxClockSkew           time.Duration
	LockTTL                time.Duration
	DefaultRateLimitPerMin int

	BaseFareCents    int64
	PerKMCents       int64
	PerMinuteCents   int64
	PerDispatchCents int64
	PerPingCents     int64
}

// Load reads .env (if present, non-overriding) and then the environment.
func Load() (Config, error) {
	loadDotEnv(".env")

	dsn, err := resolveDatabaseURL()
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Env:             env("APP_ENV", "development"),
		ServiceName:     env("SERVICE_NAME", "waypoint-api"),
		Version:         env("APP_VERSION", "dev"),
		HTTPAddr:        env("HTTP_ADDR", ":8080"),
		ShutdownTimeout: duration("SHUTDOWN_TIMEOUT", 15*time.Second),
		LogLevel:        env("LOG_LEVEL", "info"),
		CORSOrigins:     splitList(env("CORS_ORIGINS", "http://localhost:3000")),

		DatabaseURL: dsn,
		DBMaxConns:  int32(intEnv("DB_MAX_CONNS", 20)),

		RedisAddr:     env("REDIS_ADDR", ""),
		RedisPassword: firstNonEmpty(os.Getenv("REDIS_PASSWORD"), os.Getenv("REDIS_AUTH_TOKEN")),
		RedisDB:       intEnv("REDIS_DB", 0),
		RedisTLS:      boolEnv("REDIS_TLS", false),

		JWTSecret:      os.Getenv("JWT_SECRET"),
		BootstrapToken: os.Getenv("BOOTSTRAP_TOKEN"),
		AutoMigrate:    boolEnv("AUTO_MIGRATE", false),

		WorkerEnabled: boolEnv("WORKER_ENABLED", false),
		WorkerGroup:   env("WORKER_GROUP", "waypoint-workers"),

		DispatchRadiusMeters:   floatEnv("DISPATCH_RADIUS_M", 5000),
		DispatchMaxCandidates:  intEnv("DISPATCH_MAX_CANDIDATES", 25),
		MaxDispatchAttempts:    intEnv("MAX_DISPATCH_ATTEMPTS", 10),
		DriverStaleAfter:       duration("DRIVER_STALE_AFTER", 90*time.Second),
		MaxPingAge:             duration("MAX_PING_AGE", 120*time.Second),
		MaxClockSkew:           duration("MAX_CLOCK_SKEW", 30*time.Second),
		LockTTL:                duration("LOCK_TTL", 8*time.Second),
		DefaultRateLimitPerMin: intEnv("DEFAULT_RATE_LIMIT", 600),

		BaseFareCents:    int64(intEnv("PLAN_BASE_FARE_CENTS", 250)),
		PerKMCents:       int64(intEnv("PLAN_PER_KM_CENTS", 120)),
		PerMinuteCents:   int64(intEnv("PLAN_PER_MIN_CENTS", 25)),
		PerDispatchCents: int64(intEnv("PLAN_PER_DISPATCH_CENTS", 5)),
		PerPingCents:     int64(intEnv("PLAN_PER_PING_CENTS", 0)),
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate enforces fail-fast startup invariants.
func (c Config) Validate() error {
	var errs []string
	if c.DatabaseURL == "" {
		errs = append(errs, "DATABASE_URL is required (or DB_HOST, DB_NAME, DB_USER and DB_PASSWORD)")
	}
	if c.RedisAddr == "" {
		errs = append(errs, "REDIS_ADDR is required")
	}
	if c.JWTSecret == "" {
		errs = append(errs, "JWT_SECRET is required")
	} else if len(c.JWTSecret) < 32 && c.Env != "test" && c.Env != "development" {
		errs = append(errs, "JWT_SECRET must be at least 32 bytes outside development/test")
	}
	if c.DispatchRadiusMeters <= 0 {
		errs = append(errs, "DISPATCH_RADIUS_M must be positive")
	}
	if c.DriverStaleAfter <= 0 || c.LockTTL <= 0 {
		errs = append(errs, "DRIVER_STALE_AFTER and LOCK_TTL must be positive")
	}
	if c.DBMaxConns <= 0 {
		errs = append(errs, "DB_MAX_CONNS must be positive")
	}
	if len(errs) > 0 {
		return fmt.Errorf("invalid configuration: %s", strings.Join(errs, "; "))
	}
	return nil
}

// LogLevelIndex maps a level name to a slog level value.
func (c Config) LogLevelIndex() int {
	switch strings.ToLower(c.LogLevel) {
	case "debug":
		return -4
	case "warn", "warning":
		return 4
	case "error":
		return 8
	default:
		return 0
	}
}

// Pricing returns billable plan rates.
func (c Config) Pricing() (base, perKM, perMin, perDispatch, perPing int64) {
	return c.BaseFareCents, c.PerKMCents, c.PerMinuteCents, c.PerDispatchCents, c.PerPingCents
}

// GenerateSecret is a helper for local bootstrap only. Production secrets come
// from the environment / Secrets Manager.
func GenerateSecret(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ResolveDatabaseURL returns DATABASE_URL, or assembles a libpq URL from the
// discrete DB_* variables used by managed environments (ECS + Secrets Manager).
// The migration binary uses this so credentials never need to be concatenated
// into an environment variable by the deployment tooling.
func ResolveDatabaseURL() (string, error) {
	loadDotEnv(".env")
	dsn, err := resolveDatabaseURL()
	if err != nil {
		return "", err
	}
	if dsn == "" {
		return "", fmt.Errorf("DATABASE_URL is required (or DB_HOST, DB_NAME, DB_USER and DB_PASSWORD)")
	}
	return dsn, nil
}

func resolveDatabaseURL() (string, error) {
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		return dsn, nil
	}

	host := strings.TrimSpace(os.Getenv("DB_HOST"))
	name := strings.TrimSpace(os.Getenv("DB_NAME"))
	user := strings.TrimSpace(os.Getenv("DB_USER"))
	password := os.Getenv("DB_PASSWORD")
	if host == "" && name == "" && user == "" && password == "" {
		return "", nil
	}
	if host == "" || name == "" || user == "" || password == "" {
		return "", fmt.Errorf("incomplete database configuration: DB_HOST, DB_NAME, DB_USER and DB_PASSWORD are all required when DATABASE_URL is absent")
	}

	port := env("DB_PORT", "5432")
	sslmode := env("DB_SSL_MODE", "require")
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(user, password),
		Host:   net.JoinHostPort(host, port),
		Path:   "/" + name,
	}
	query := u.Query()
	query.Set("sslmode", sslmode)
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func boolEnv(key string, fallback bool) bool {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return parsed
}

func intEnv(key string, fallback int) int {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return parsed
}

func floatEnv(key string, fallback float64) float64 {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func duration(key string, fallback time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return parsed
}

func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// loadDotEnv loads KEY=VALUE pairs without overwriting real environment values.
// It is intentionally tiny and dependency-free; .env is for local dev only.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}
