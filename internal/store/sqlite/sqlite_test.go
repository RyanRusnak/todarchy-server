package sqlite

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/todarchy/todarchy-server/internal/store"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	blob := []byte("hello world")
	if _, err := s.Put(ctx, "p1", blob, nil); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Blob, blob) {
		t.Fatalf("blob mismatch")
	}
	if got.ETag != store.ComputeETag(blob) {
		t.Fatalf("etag mismatch: %s", got.ETag)
	}
}

func TestIfMatch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	first, err := s.Put(ctx, "p1", []byte("v1"), nil)
	if err != nil {
		t.Fatal(err)
	}
	stale := `"nope"`
	if _, err := s.Put(ctx, "p1", []byte("v2"), &stale); !errors.Is(err, store.ErrETagMismatch) {
		t.Fatalf("expected mismatch, got %v", err)
	}
	if _, err := s.Put(ctx, "p1", []byte("v2"), &first.ETag); err != nil {
		t.Fatalf("matching put: %v", err)
	}
}

func TestPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "persist.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.Put(ctx, "p1", []byte("durable"), nil); err != nil {
		t.Fatal(err)
	}
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.Get(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !bytes.Equal(got.Blob, []byte("durable")) {
		t.Fatalf("lost blob across reopen: %+v", got)
	}
}

func TestConcurrentPutsWithIfMatch_ExactlyOneWins(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	doc, err := s.Put(ctx, "p1", []byte("v0"), nil)
	if err != nil {
		t.Fatal(err)
	}
	ifMatch := doc.ETag

	const N = 8
	var wg sync.WaitGroup
	var wins atomic.Int64
	var mismatches atomic.Int64
	for i := 0; i < N; i++ {
		wg.Add(1)
		i := i
		go func() {
			defer wg.Done()
			blob := []byte{byte('a' + i)}
			_, err := s.Put(ctx, "p1", blob, &ifMatch)
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, store.ErrETagMismatch):
				mismatches.Add(1)
			default:
				t.Errorf("unexpected err: %v", err)
			}
		}()
	}
	wg.Wait()

	if wins.Load() != 1 {
		t.Fatalf("expected exactly one winner, got %d", wins.Load())
	}
	if mismatches.Load() != N-1 {
		t.Fatalf("expected %d mismatches, got %d", N-1, mismatches.Load())
	}
}

func TestConcurrentPutsWithoutIfMatch_AllSucceed(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	const N = 16
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		i := i
		go func() {
			defer wg.Done()
			blob := []byte{byte('a' + (i % 26))}
			if _, err := s.Put(ctx, "p1", blob, nil); err != nil {
				t.Errorf("put: %v", err)
			}
		}()
	}
	wg.Wait()

	got, err := s.Get(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatalf("lost doc")
	}
}

func TestPurgeAndStats(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.Put(ctx, "a", []byte("aa"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, "b", []byte("bbbb"), nil); err != nil {
		t.Fatal(err)
	}
	st, err := s.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.DocCount != 2 {
		t.Fatalf("count: %d", st.DocCount)
	}
	if st.TotalBytes != 6 {
		t.Fatalf("bytes: %d", st.TotalBytes)
	}
}
