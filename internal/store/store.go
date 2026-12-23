// Package store defines the persistence contract for short links and
// provides an in-memory implementation. A Redis implementation lives in
// redis.go.
package store

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrNotFound is returned when a code does not exist or has expired.
	ErrNotFound = errors.New("store: link not found")
	// ErrExists is returned by Create when the code is already taken.
	ErrExists = errors.New("store: code already exists")
)

// Link is a stored short link.
type Link struct {
	Code      string
	URL       string
	CreatedAt time.Time
	ExpiresAt time.Time // zero value means the link never expires
	Hits      int64
}

// Expired reports whether the link has expired at time now.
func (l Link) Expired(now time.Time) bool {
	return !l.ExpiresAt.IsZero() && !now.Before(l.ExpiresAt)
}

// Store persists links. Implementations must be safe for concurrent use.
// Expired links must behave exactly like missing ones.
type Store interface {
	// Create saves a new link. It returns ErrExists if the code is taken
	// by a link that has not expired.
	Create(ctx context.Context, l Link) error
	// Get returns a link without modifying it.
	Get(ctx context.Context, code string) (Link, error)
	// Resolve atomically increments the hit counter and returns the
	// updated link. It is used on the redirect path.
	Resolve(ctx context.Context, code string) (Link, error)
	// Ping reports whether the backend is reachable.
	Ping(ctx context.Context) error
	// Close releases resources held by the store.
	Close() error
}
