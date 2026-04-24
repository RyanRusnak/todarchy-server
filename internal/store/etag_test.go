package store

import "testing"

func TestComputeETag_Stable(t *testing.T) {
	blob := []byte("hello world")
	a := ComputeETag(blob)
	b := ComputeETag(blob)
	if a != b {
		t.Fatalf("expected stable etag, got %q and %q", a, b)
	}
	if len(a) != 66 { // 64 hex chars + 2 quotes
		t.Fatalf("expected 66-char quoted etag, got %d: %q", len(a), a)
	}
	if a[0] != '"' || a[len(a)-1] != '"' {
		t.Fatalf("expected quoted etag, got %q", a)
	}
}

func TestComputeETag_Different(t *testing.T) {
	if ComputeETag([]byte("a")) == ComputeETag([]byte("b")) {
		t.Fatalf("distinct blobs produced the same etag")
	}
}

func TestComputeETag_Empty(t *testing.T) {
	got := ComputeETag(nil)
	want := ComputeETag([]byte{})
	if got != want {
		t.Fatalf("nil and empty-slice etags diverged: %q vs %q", got, want)
	}
}
