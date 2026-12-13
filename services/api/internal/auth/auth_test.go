package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
	"github.com/waypoint/fleet-dispatch/services/api/internal/fakes"
)

func newAuthFixture(t *testing.T) (*Service, *fakes.Repo, core.Tenant, *fakes.Clock) {
	t.Helper()
	clock := fakes.NewClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	repo := fakes.NewRepo(clock)
	tenant := core.Tenant{ID: "t1", Slug: "alpha", Name: "Alpha", Plan: "standard",
		RateLimitPerMin: 120, Status: core.TenantStatusActive, CreatedAt: clock.Now()}
	if err := repo.CreateTenant(context.Background(), tenant); err != nil {
		t.Fatal(err)
	}
	return NewService(repo, "test-secret-at-least-32-bytes-long!!", clock), repo, tenant, clock
}

func TestAPIKeyAuthenticationAndRevocation(t *testing.T) {
	svc, repo, tenant, clock := newAuthFixture(t)
	plaintext, key, err := GenerateAPIKey(tenant.ID, "dispatch", core.RoleDispatcher, nil, clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAPIKey(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	identity, err := svc.Authenticate(context.Background(), plaintext)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if identity.TenantID != tenant.ID || identity.Role != core.RoleDispatcher || identity.RateLimitPerMin != 120 {
		t.Fatalf("unexpected identity: %+v", identity)
	}

	// Wrong key and revoked key are rejected.
	if _, err := svc.Authenticate(context.Background(), "fdk_wrong"); !errors.Is(err, core.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for unknown key, got %v", err)
	}
	if _, err := repo.RevokeAPIKey(context.Background(), tenant.ID, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(context.Background(), plaintext); !errors.Is(err, core.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for revoked key, got %v", err)
	}
}

func TestSuspendedTenantCannotAuthenticate(t *testing.T) {
	svc, repo, tenant, clock := newAuthFixture(t)
	plaintext, key, _ := GenerateAPIKey(tenant.ID, "admin", core.RoleAdmin, nil, clock.Now())
	if err := repo.CreateAPIKey(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	jwt, err := SignJWT([]byte("test-secret-at-least-32-bytes-long!!"), Claims{
		TenantID: tenant.ID, Role: core.RoleAdmin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SetTenantStatus(tenant.ID, "suspended"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(context.Background(), plaintext); !errors.Is(err, core.ErrUnauthorized) {
		t.Fatalf("suspended tenant api key should be rejected, got %v", err)
	}
	if _, err := svc.Authenticate(context.Background(), jwt); !errors.Is(err, core.ErrUnauthorized) {
		t.Fatalf("suspended tenant jwt should be rejected, got %v", err)
	}
}

func TestJWTSigningAndVerification(t *testing.T) {
	secret := []byte("test-secret-at-least-32-bytes-long!!")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	token, err := SignJWT(secret, Claims{
		TenantID: "t1", Role: core.RoleDispatcher, DriverID: "d1",
		IssuedAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := ParseJWT(secret, token, now)
	if err != nil {
		t.Fatal(err)
	}
	if claims.TenantID != "t1" || claims.Role != core.RoleDispatcher || claims.DriverID != "d1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if _, err := ParseJWT(secret, token, now.Add(2*time.Hour)); err == nil {
		t.Fatal("expired token should fail")
	}
	if _, err := ParseJWT([]byte("different-secret-which-is-long-enough"), token, now); err == nil {
		t.Fatal("token signed with another secret should fail")
	}
	if _, err := ParseJWT(secret, token+"x", now); err == nil {
		t.Fatal("tampered token should fail")
	}
}

func TestInvalidRoleRejected(t *testing.T) {
	if _, _, err := GenerateAPIKey("t1", "x", core.Role("superuser"), nil, time.Now()); err == nil {
		t.Fatal("expected invalid role error")
	}
	if _, err := SignJWT([]byte("secret-long-enough-for-tests-123456"), Claims{TenantID: "t1"}); err == nil {
		t.Fatal("expected missing role error")
	}
}
