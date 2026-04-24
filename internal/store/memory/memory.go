// Package memory provides an in-memory Store backend. It is intended
// for tests and ephemeral deploys; there is no persistence.
package memory

import (
	"bytes"
	"context"
	"sync"
	"time"

	"github.com/todarchy/todarchy-server/internal/store"
)

type Store struct {
	mu   sync.RWMutex
	docs map[string]*store.Doc
	now  func() time.Time
}

func New() *Store {
	return &Store{
		docs: make(map[string]*store.Doc),
		now:  time.Now,
	}
}

func (s *Store) Get(_ context.Context, id string) (*store.Doc, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.docs[id]
	if !ok {
		return nil, nil
	}
	return cloneDoc(d), nil
}

func (s *Store) Put(_ context.Context, id string, blob []byte, ifMatch *string) (*store.Doc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	existing, ok := s.docs[id]
	if ifMatch != nil {
		currentETag := ""
		if ok {
			currentETag = existing.ETag
		}
		if *ifMatch != currentETag {
			return nil, store.ErrETagMismatch
		}
	}
	etag := store.ComputeETag(blob)
	buf := make([]byte, len(blob))
	copy(buf, blob)
	doc := &store.Doc{
		ID:        id,
		Blob:      buf,
		ETag:      etag,
		UpdatedAt: now,
	}
	if ok {
		doc.CreatedAt = existing.CreatedAt
	} else {
		doc.CreatedAt = now
	}
	s.docs[id] = doc
	return cloneDoc(doc), nil
}

func (s *Store) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.docs, id)
	return nil
}

func (s *Store) Stats(_ context.Context) (store.Stats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var st store.Stats
	st.DocCount = int64(len(s.docs))
	for _, d := range s.docs {
		st.TotalBytes += int64(len(d.Blob))
		if st.Oldest.IsZero() || d.CreatedAt.Before(st.Oldest) {
			st.Oldest = d.CreatedAt
		}
	}
	return st, nil
}

func (s *Store) Purge(_ context.Context, olderThan time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, d := range s.docs {
		if d.UpdatedAt.Before(olderThan) {
			delete(s.docs, id)
			n++
		}
	}
	return n, nil
}

func (s *Store) Close() error { return nil }

func cloneDoc(d *store.Doc) *store.Doc {
	out := *d
	out.Blob = bytes.Clone(d.Blob)
	return &out
}
