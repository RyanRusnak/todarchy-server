// Package hub holds the v2 WebSocket fan-out for doc-change
// notifications. v1 ships the type signatures only; implementation
// lands with the Swift/Linux client integration.
package hub

import (
	"context"
	"errors"
)

// ErrNotImplemented is returned by every v1 Hub method. It exists so
// the rest of the codebase can depend on the interface today without
// accidentally enabling half-built subscription behavior.
var ErrNotImplemented = errors.New("hub: not implemented in v1")

// Event is emitted whenever a doc changes.
type Event struct {
	ID   string `json:"id"`
	ETag string `json:"etag"`
}

// Hub is the WS fan-out contract.
type Hub interface {
	// Publish notifies all subscribers of id about a new etag.
	Publish(ctx context.Context, ev Event) error
	// Subscribe registers ids for the given subscriber. Returns a
	// channel that emits Events until ctx is cancelled.
	Subscribe(ctx context.Context, ids []string) (<-chan Event, error)
	// Close releases all subscribers.
	Close() error
}

// Stub is the v1 placeholder: every method is ErrNotImplemented.
type Stub struct{}

func (Stub) Publish(context.Context, Event) error                     { return ErrNotImplemented }
func (Stub) Subscribe(context.Context, []string) (<-chan Event, error) { return nil, ErrNotImplemented }
func (Stub) Close() error                                             { return nil }
