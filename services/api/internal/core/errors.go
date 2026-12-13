package core

import "errors"

// Sentinel errors mapped to HTTP status codes at the API boundary.
var (
	ErrNotFound            = errors.New("not found")
	ErrConflict            = errors.New("conflict")
	ErrUnauthorized        = errors.New("unauthorized")
	ErrForbidden           = errors.New("forbidden")
	ErrValidation          = errors.New("validation failed")
	ErrRateLimited         = errors.New("rate limit exceeded")
	ErrStalePing           = errors.New("stale location ping")
	ErrInvalidTransition   = errors.New("invalid order transition")
	ErrNoDriverAvailable   = errors.New("no driver available")
	ErrLockUnavailable     = errors.New("driver lock unavailable")
	ErrIdempotencyConflict = errors.New("idempotency key reuse with different payload")
)
