package memory

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/todarchy/todarchy-server/internal/store"
)

func TestRoundTrip(t *testing.T) {
	s := New()
	ctx := context.Background()
	blob := []byte("hello")

	doc, err := s.Put(ctx, "p1", blob, nil)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	if doc.ETag != store.ComputeETag(blob) {
		t.Fatalf("etag mismatch: got %s", doc.ETag)
	}

	got, err := s.Get(ctx, "p1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !bytes.Equal(got.Blob, blob) {
		t.Fatalf("blob mismatch: %q vs %q", got.Blob, blob)
	}
}

func TestGetMissing(t *testing.T) {
	s := New()
	d, err := s.Get(context.Background(), "missing")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if d != nil {
		t.Fatalf("expected nil doc, got %+v", d)
	}
}

func TestETagStable(t *testing.T) {
	s := New()
	ctx := context.Background()
	blob := []byte("same")

	a, err := s.Put(ctx, "p1", blob, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Put(ctx, "p1", blob, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a.ETag != b.ETag {
		t.Fatalf("etag for identical blob changed: %s -> %s", a.ETag, b.ETag)
	}
}

func TestIfMatch(t *testing.T) {
	s := New()
	ctx := context.Background()

	// Creating a new doc with If-Match="" should succeed.
	empty := ""
	first, err := s.Put(ctx, "p1", []byte("v1"), &empty)
	if err != nil {
		t.Fatalf("initial put: %v", err)
	}

	// Stale If-Match -> mismatch.
	stale := `"deadbeef"`
	if _, err := s.Put(ctx, "p1", []byte("v2"), &stale); !errors.Is(err, store.ErrETagMismatch) {
		t.Fatalf("expected ErrETagMismatch, got %v", err)
	}

	// Correct If-Match -> succeeds.
	next, err := s.Put(ctx, "p1", []byte("v2"), &first.ETag)
	if err != nil {
		t.Fatalf("matching put: %v", err)
	}
	if next.ETag == first.ETag {
		t.Fatalf("etag did not change after update")
	}

	// No If-Match -> always succeeds.
	if _, err := s.Put(ctx, "p1", []byte("v3"), nil); err != nil {
		t.Fatalf("put without if-match: %v", err)
	}
}

func TestDelete(t *testing.T) {
	s := New()
	ctx := context.Background()
	if _, err := s.Put(ctx, "p1", []byte("x"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "p1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	got, _ := s.Get(ctx, "p1")
	if got != nil {
		t.Fatalf("expected nil after delete, got %+v", got)
	}
	// Deleting a missing doc is a no-op.
	if err := s.Delete(ctx, "missing"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestStatsAndPurge(t *testing.T) {
	s := New()
	ctx := context.Background()
	s.now = func() time.Time { return time.Unix(1_000, 0) }
	if _, err := s.Put(ctx, "old", []byte("o"), nil); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Unix(10_000, 0) }
	if _, err := s.Put(ctx, "new", []byte("nnn"), nil); err != nil {
		t.Fatal(err)
	}

	st, err := s.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.DocCount != 2 || st.TotalBytes != 4 {
		t.Fatalf("stats: %+v", st)
	}
	if !st.Oldest.Equal(time.Unix(1_000, 0)) {
		t.Fatalf("oldest: %v", st.Oldest)
	}

	n, err := s.Purge(ctx, time.Unix(5_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 purged, got %d", n)
	}
	if got, _ := s.Get(ctx, "old"); got != nil {
		t.Fatalf("old doc should have been purged")
	}
	if got, _ := s.Get(ctx, "new"); got == nil {
		t.Fatalf("new doc should remain")
	}
}

func TestIsolation_GetReturnsCopy(t *testing.T) {
	// Mutating the blob returned from Get must not affect the stored
	// value — otherwise handlers could corrupt state by accident.
	s := New()
	ctx := context.Background()
	if _, err := s.Put(ctx, "p1", []byte("abc"), nil); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, "p1")
	got.Blob[0] = 'z'
	again, _ := s.Get(ctx, "p1")
	if again.Blob[0] != 'a' {
		t.Fatalf("Get returned alias; got %q after mutation", again.Blob)
	}
}
