package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/todarchy/todarchy-server/internal/store"
	"github.com/todarchy/todarchy-server/internal/store/memory"
)

func newTestServer(t *testing.T, cfg Config) (*Server, *memory.Store) {
	t.Helper()
	if cfg.MaxDocBytes == 0 {
		cfg.MaxDocBytes = 1024
	}
	st := memory.New()
	return New(cfg, st), st
}

func doReq(t *testing.T, h http.Handler, method, url string, body []byte, headers map[string]string) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, url, r)
	if body != nil && headers["Content-Type"] == "" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Result()
}

func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return b
}

func TestHealthz(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodGet, "/healthz", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	if got := string(readBody(t, resp)); got != "ok" {
		t.Fatalf("body: %q", got)
	}
}

func TestPutThenGetRoundTrip(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	blob := []byte("ciphertext")

	put := doReq(t, srv, http.MethodPut, "/doc/p1", blob, nil)
	if put.StatusCode != http.StatusNoContent {
		t.Fatalf("put status: %d", put.StatusCode)
	}
	etag := put.Header.Get("ETag")
	if etag == "" {
		t.Fatalf("no etag on put response")
	}
	if put.Header.Get("Last-Modified") == "" {
		t.Fatalf("no Last-Modified on put response")
	}

	get := doReq(t, srv, http.MethodGet, "/doc/p1", nil, nil)
	if get.StatusCode != http.StatusOK {
		t.Fatalf("get status: %d", get.StatusCode)
	}
	if !bytes.Equal(readBody(t, get), blob) {
		t.Fatalf("body mismatch")
	}
	if get.Header.Get("ETag") != etag {
		t.Fatalf("etag mismatch between put and get")
	}
	if ct := get.Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("content-type: %q", ct)
	}
}

func TestETagStable(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	blob := []byte("same")
	a := doReq(t, srv, http.MethodPut, "/doc/p1", blob, nil)
	b := doReq(t, srv, http.MethodPut, "/doc/p1", blob, nil)
	if a.Header.Get("ETag") != b.Header.Get("ETag") {
		t.Fatalf("etag changed for identical blob")
	}
}

func TestIfMatch(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	put := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("v1"), nil)
	etag := put.Header.Get("ETag")

	// Stale If-Match -> 412.
	stale := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("v2"),
		map[string]string{"If-Match": `"stale"`, "Content-Type": "application/octet-stream"})
	if stale.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412, got %d", stale.StatusCode)
	}
	var eb errorBody
	_ = json.NewDecoder(stale.Body).Decode(&eb)
	if eb.Error != CodeETagMismatch {
		t.Fatalf("error code: %q", eb.Error)
	}

	// Correct If-Match -> 204.
	ok := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("v2"),
		map[string]string{"If-Match": etag, "Content-Type": "application/octet-stream"})
	if ok.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", ok.StatusCode)
	}

	// No If-Match -> always succeeds.
	free := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("v3"), nil)
	if free.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", free.StatusCode)
	}
}

func TestIfNoneMatch(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	put := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("x"), nil)
	etag := put.Header.Get("ETag")

	resp := doReq(t, srv, http.MethodGet, "/doc/p1", nil,
		map[string]string{"If-None-Match": etag})
	if resp.StatusCode != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", resp.StatusCode)
	}

	// Different etag -> 200.
	resp2 := doReq(t, srv, http.MethodGet, "/doc/p1", nil,
		map[string]string{"If-None-Match": `"nope"`})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp2.StatusCode)
	}

	// Wildcard -> 304.
	resp3 := doReq(t, srv, http.MethodGet, "/doc/p1", nil,
		map[string]string{"If-None-Match": "*"})
	if resp3.StatusCode != http.StatusNotModified {
		t.Fatalf("wildcard expected 304, got %d", resp3.StatusCode)
	}
}

func TestGetNotFound(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodGet, "/doc/nope", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	var eb errorBody
	_ = json.NewDecoder(resp.Body).Decode(&eb)
	if eb.Error != CodeNotFound {
		t.Fatalf("error code: %q", eb.Error)
	}
}

func TestMalformedID(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	cases := []string{
		"/doc/%2E%2E%2Fetc",         // encoded "../etc"
		"/doc/has%20space",
		"/doc/" + strings.Repeat("a", 65),
		"/doc/bad$char",
		"/doc/foo.bar",
	}
	for _, path := range cases {
		t.Run(path, func(t *testing.T) {
			resp := doReq(t, srv, http.MethodGet, path, nil, nil)
			if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusNotFound {
				// chi's router may 404 before reaching the handler for
				// some forms (e.g. empty segments), which is also a
				// valid rejection for malformed input.
				t.Fatalf("expected 400 or 404 for %q, got %d", path, resp.StatusCode)
			}
		})
	}
}

func TestOversizedBody(t *testing.T) {
	srv, _ := newTestServer(t, Config{MaxDocBytes: 16})
	body := bytes.Repeat([]byte("x"), 32)

	// With Content-Length: rejected up front.
	resp := doReq(t, srv, http.MethodPut, "/doc/p1", body, nil)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", resp.StatusCode)
	}
	var eb errorBody
	_ = json.NewDecoder(resp.Body).Decode(&eb)
	if eb.Error != CodeDocTooLarge {
		t.Fatalf("error code: %q", eb.Error)
	}
}

func TestUnsupportedContentType(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("x"),
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got %d", resp.StatusCode)
	}
}

func TestAcceptsOctetStreamWithCharset(t *testing.T) {
	// Parameters after the type should still be accepted.
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("x"),
		map[string]string{"Content-Type": "application/octet-stream; charset=binary"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", resp.StatusCode)
	}
}

func TestDelete(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	doReq(t, srv, http.MethodPut, "/doc/p1", []byte("x"), nil)

	del := doReq(t, srv, http.MethodDelete, "/doc/p1", nil, nil)
	if del.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status: %d", del.StatusCode)
	}

	get := doReq(t, srv, http.MethodGet, "/doc/p1", nil, nil)
	if get.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", get.StatusCode)
	}

	// Deleting an already-gone doc stays 204.
	again := doReq(t, srv, http.MethodDelete, "/doc/p1", nil, nil)
	if again.StatusCode != http.StatusNoContent {
		t.Fatalf("delete-missing status: %d", again.StatusCode)
	}
}

func TestCORSPreflight(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	req := httptest.NewRequest(http.MethodOptions, "/doc/p1", nil)
	req.Header.Set("Origin", "https://example.com")
	req.Header.Set("Access-Control-Request-Method", "PUT")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status: %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing allow-origin")
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Allow-Methods"), "PUT") {
		t.Fatalf("allow-methods: %q", rec.Header().Get("Access-Control-Allow-Methods"))
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "If-Match") {
		t.Fatalf("allow-headers: %q", rec.Header().Get("Access-Control-Allow-Headers"))
	}
}

func TestConcurrentPutsWithIfMatch_ExactlyOneWins(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	first := doReq(t, srv, http.MethodPut, "/doc/p1", []byte("v0"), nil)
	etag := first.Header.Get("ETag")

	const N = 8
	var wg sync.WaitGroup
	var wins atomic.Int64
	var mismatches atomic.Int64
	for i := 0; i < N; i++ {
		wg.Add(1)
		i := i
		go func() {
			defer wg.Done()
			resp := doReq(t, srv, http.MethodPut, "/doc/p1", []byte{byte('a' + i)},
				map[string]string{"If-Match": etag, "Content-Type": "application/octet-stream"})
			switch resp.StatusCode {
			case http.StatusNoContent:
				wins.Add(1)
			case http.StatusPreconditionFailed:
				mismatches.Add(1)
			default:
				t.Errorf("unexpected status %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly one winner, got %d", wins.Load())
	}
	if mismatches.Load() != N-1 {
		t.Fatalf("expected %d losers, got %d", N-1, mismatches.Load())
	}
}

func TestErrorBodyShape(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodGet, "/doc/nope", nil, nil)
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("error content-type: %q", ct)
	}
	var eb errorBody
	if err := json.NewDecoder(resp.Body).Decode(&eb); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if eb.Error == "" || eb.Message == "" {
		t.Fatalf("error body missing fields: %+v", eb)
	}
}

func TestAdminRoutesDisabledByDefault(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodGet, "/admin/stats", nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when admin disabled, got %d", resp.StatusCode)
	}
}

func TestAdminRoutesWithToken(t *testing.T) {
	srv, st := newTestServer(t, Config{AdminToken: "secret"})
	_, _ = st.Put(nil, "p1", []byte("x"), nil)

	// Missing token.
	resp := doReq(t, srv, http.MethodGet, "/admin/stats", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Wrong token.
	resp = doReq(t, srv, http.MethodGet, "/admin/stats", nil,
		map[string]string{"Authorization": "Bearer nope"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Right token.
	resp = doReq(t, srv, http.MethodGet, "/admin/stats", nil,
		map[string]string{"Authorization": "Bearer secret"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var stats store.Stats
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if stats.DocCount != 1 {
		t.Fatalf("doc count: %d", stats.DocCount)
	}
}
