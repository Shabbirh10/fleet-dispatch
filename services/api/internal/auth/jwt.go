package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/waypoint/fleet-dispatch/services/api/internal/core"
)

// Claims is the HS256 JWT payload for operator/driver tokens.
type Claims struct {
	Subject   string    `json:"sub"`
	TenantID  string    `json:"tid"`
	Role      core.Role `json:"role"`
	DriverID  string    `json:"driver_id,omitempty"`
	IssuedAt  time.Time `json:"iat"`
	ExpiresAt time.Time `json:"exp"`
	ID        string    `json:"jti"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

// SignJWT creates an HS256 token. ExpiresAt defaults to one hour from IssuedAt.
func SignJWT(secret []byte, claims Claims) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("jwt secret is empty")
	}
	if !claims.Role.Valid() {
		return "", fmt.Errorf("invalid role %q", claims.Role)
	}
	if claims.TenantID == "" {
		return "", errors.New("tenant id is required")
	}
	if claims.IssuedAt.IsZero() {
		claims.IssuedAt = time.Now().UTC()
	}
	if claims.ExpiresAt.IsZero() {
		claims.ExpiresAt = claims.IssuedAt.Add(time.Hour)
	}
	if claims.ID == "" {
		claims.ID = uuid.NewString()
	}
	header, err := json.Marshal(jwtHeader{Alg: "HS256", Typ: "JWT"})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := b64(header) + "." + b64(payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signingInput))
	return signingInput + "." + b64(mac.Sum(nil)), nil
}

// ParseJWT verifies the signature and time bounds and returns the claims.
func ParseJWT(secret []byte, token string, now time.Time) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("malformed token")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, errors.New("malformed header")
	}
	var header jwtHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil || header.Alg != "HS256" {
		return Claims{}, errors.New("unsupported algorithm")
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expected := mac.Sum(nil)
	actual, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(expected, actual) {
		return Claims{}, errors.New("invalid signature")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, errors.New("malformed payload")
	}
	var claims Claims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return Claims{}, errors.New("malformed claims")
	}
	if claims.TenantID == "" || !claims.Role.Valid() {
		return Claims{}, errors.New("missing tenant or invalid role")
	}
	if claims.ExpiresAt.IsZero() || !now.Before(claims.ExpiresAt) {
		return Claims{}, errors.New("token expired")
	}
	if !claims.IssuedAt.IsZero() && claims.IssuedAt.After(now.Add(5*time.Minute)) {
		return Claims{}, errors.New("token issued in the future")
	}
	return claims, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
