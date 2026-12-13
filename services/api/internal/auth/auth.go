// Package auth implements credential issuance and verification: high-entropy
// hashed API keys, HS256 JWTs, and role claims. Transport middleware lives in
// httpapi so this package stays usable from workers and tests.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// Identity is the authenticated caller attached to a request context.
type Identity struct {
	TenantID        string
	TenantSlug      string
	Role            core.Role
	DriverID        string
	KeyID           string
	RateLimitPerMin int
	Method          string
}

// Authenticator verifies a raw credential.
type Authenticator interface {
	Authenticate(ctx context.Context, raw string) (Identity, error)
}

// Service verifies API keys and JWTs against the repository.
type Service struct {
	repo      core.Repository
	jwtSecret []byte
	clock     core.Clock
}

// NewService constructs the authenticator.
func NewService(repo core.Repository, jwtSecret string, clock core.Clock) *Service {
	if clock == nil {
		clock = core.SystemClock{}
	}
	return &Service{repo: repo, jwtSecret: []byte(jwtSecret), clock: clock}
}

// HashAPIKey returns the SHA-256 digest stored in the database. API keys are
// generated with 192 bits of entropy, so a fast hash is appropriate (unlike
// user-chosen passwords, which would require bcrypt/argon2).
func HashAPIKey(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// GenerateAPIKey creates a new plaintext key and its persisted representation.
// The plaintext value is returned to the caller exactly once.
func GenerateAPIKey(tenantID, name string, role core.Role, driverID *string, now time.Time) (string, core.APIKey, error) {
	if !role.Valid() {
		return "", core.APIKey{}, fmt.Errorf("%w: invalid role %q", core.ErrValidation, role)
	}
	secretBytes := make([]byte, 24)
	if _, err := rand.Read(secretBytes); err != nil {
		return "", core.APIKey{}, fmt.Errorf("generate api key: %w", err)
	}
	plaintext := "fdk_" + base64.RawURLEncoding.EncodeToString(secretBytes)
	prefix := plaintext[:12]
	key := core.APIKey{
		ID:        uuid.NewString(),
		TenantID:  tenantID,
		Name:      name,
		Prefix:    prefix,
		Hash:      HashAPIKey(plaintext),
		Role:      role,
		DriverID:  driverID,
		CreatedAt: now.UTC(),
	}
	return plaintext, key, nil
}

// Authenticate accepts an API key or an HS256 JWT.
func (s *Service) Authenticate(ctx context.Context, raw string) (Identity, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(raw, "Bearer "))
	if raw == "" {
		return Identity{}, fmt.Errorf("%w: missing credential", core.ErrUnauthorized)
	}

	if strings.HasPrefix(raw, "fdk_") {
		key, tenant, err := s.repo.LookupAPIKey(ctx, HashAPIKey(raw))
		if err != nil {
			if errors.Is(err, core.ErrNotFound) {
				return Identity{}, fmt.Errorf("%w: unknown api key", core.ErrUnauthorized)
			}
			return Identity{}, err
		}
		if key.Revoked() {
			return Identity{}, fmt.Errorf("%w: api key revoked", core.ErrUnauthorized)
		}
		if tenant.Status != core.TenantStatusActive {
			return Identity{}, fmt.Errorf("%w: tenant suspended", core.ErrUnauthorized)
		}
		if key.Role == core.RoleDriver && (key.DriverID == nil || *key.DriverID == "") {
			return Identity{}, fmt.Errorf("%w: driver key missing driver_id", core.ErrUnauthorized)
		}
		// Best-effort last-used tracking; never fail auth because of it.
		_ = s.repo.TouchAPIKey(ctx, key.ID)
		return Identity{
			TenantID:        tenant.ID,
			TenantSlug:      tenant.Slug,
			Role:            key.Role,
			DriverID:        deref(key.DriverID),
			KeyID:           key.ID,
			RateLimitPerMin: tenant.RateLimitPerMin,
			Method:          "api_key",
		}, nil
	}

	claims, err := ParseJWT(s.jwtSecret, raw, s.clock.Now())
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %v", core.ErrUnauthorized, err)
	}
	tenant, err := s.repo.GetTenant(ctx, claims.TenantID)
	if err != nil {
		if errors.Is(err, core.ErrNotFound) {
			return Identity{}, fmt.Errorf("%w: tenant not found", core.ErrUnauthorized)
		}
		return Identity{}, err
	}
	if tenant.Status != core.TenantStatusActive {
		return Identity{}, fmt.Errorf("%w: tenant suspended", core.ErrUnauthorized)
	}
	return Identity{
		TenantID:        tenant.ID,
		TenantSlug:      tenant.Slug,
		Role:            claims.Role,
		DriverID:        claims.DriverID,
		KeyID:           claims.ID,
		RateLimitPerMin: tenant.RateLimitPerMin,
		Method:          "jwt",
	}, nil
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
