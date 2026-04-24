// Package store defines the persistence contract for encrypted project
// blobs and exposes errors shared across backend implementations.
package store

import (
	"context"
	"errors"
	"time"
)

// Doc is the canonical record for a single project blob.
type Doc struct {
	ID        string
	Blob      []byte
	ETag      string
	UpdatedAt time.Time
	CreatedAt time.Time
}

// Store is the persistence contract. Backends must be safe for concurrent
// use; Put must be linearizable per-id so If-Match can be enforced without
// races.
type Store interface {
	Get(ctx context.Context, id string) (*Doc, error)
	Put(ctx context.Context, id string, blob []byte, ifMatch *string) (*Doc, error)
	Delete(ctx context.Context, id string) error
	Stats(ctx context.Context) (Stats, error)
	Purge(ctx context.Context, olderThan time.Time) (int, error)
	Close() error
}

// Stats is returned by /admin/stats.
type Stats struct {
	DocCount   int64     `json:"doc_count"`
	TotalBytes int64     `json:"total_bytes"`
	Oldest     time.Time `json:"oldest"`
}

// ErrNotFound is returned by Get and Delete when no row exists. Get may
// alternatively return (nil, nil); callers should handle both shapes.
var ErrNotFound = errors.New("store: not found")

// ErrETagMismatch is returned by Put when If-Match is set and the
// current ETag differs.
var ErrETagMismatch = errors.New("store: etag mismatch")
