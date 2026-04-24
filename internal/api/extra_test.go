package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminPurge(t *testing.T) {
	srv, st := newTestServer(t, Config{AdminToken: "secret"})
	_, _ = st.Put(nil, "a", []byte("x"), nil)
	_, _ = st.Put(nil, "b", []byte("y"), nil)

	// Auth required.
	bad := doReq(t, srv, http.MethodPost, "/admin/purge", []byte(`{"older_than_days":0}`),
		map[string]string{"Content-Type": "application/json"})
	if bad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", bad.StatusCode)
	}

	// Invalid JSON.
	bad = doReq(t, srv, http.MethodPost, "/admin/purge", []byte(`not json`),
		map[string]string{"Authorization": "Bearer secret", "Content-Type": "application/json"})
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad json, got %d", bad.StatusCode)
	}

	// Zero days -> 400.
	bad = doReq(t, srv, http.MethodPost, "/admin/purge", []byte(`{"older_than_days":0}`),
		map[string]string{"Authorization": "Bearer secret", "Content-Type": "application/json"})
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on zero days, got %d", bad.StatusCode)
	}

	// Nothing is old enough to purge.
	ok := doReq(t, srv, http.MethodPost, "/admin/purge", []byte(`{"older_than_days":1}`),
		map[string]string{"Authorization": "Bearer secret", "Content-Type": "application/json"})
	if ok.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", ok.StatusCode)
	}
	if ok.Header.Get("X-Deleted") != "0" {
		t.Fatalf("X-Deleted: %q", ok.Header.Get("X-Deleted"))
	}
}

func TestHead(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	doReq(t, srv, http.MethodPut, "/doc/p1", []byte("hello"), nil)

	resp := doReq(t, srv, http.MethodHead, "/doc/p1", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if resp.Header.Get("ETag") == "" {
		t.Fatalf("HEAD missing ETag")
	}
	if resp.Header.Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("HEAD content-type: %q", resp.Header.Get("Content-Type"))
	}
	if body := readBody(t, resp); len(body) != 0 {
		t.Fatalf("HEAD returned body: %q", body)
	}

	// HEAD on missing doc -> 404.
	miss := doReq(t, srv, http.MethodHead, "/doc/nope", nil, nil)
	if miss.StatusCode != http.StatusNotFound {
		t.Fatalf("HEAD missing: %d", miss.StatusCode)
	}
}

func TestDeleteMalformedID(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodDelete, "/doc/"+strings.Repeat("a", 65), nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

func TestPutMalformedID(t *testing.T) {
	srv, _ := newTestServer(t, Config{})
	resp := doReq(t, srv, http.MethodPut, "/doc/bad.char", []byte("x"), nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
	var eb errorBody
	_ = json.NewDecoder(resp.Body).Decode(&eb)
	if eb.Error != CodeMalformedID {
		t.Fatalf("code: %q", eb.Error)
	}
}

func TestClientIPForwardedFor(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Forwarded-For", " 1.2.3.4 , 5.6.7.8")
	if got := clientIP(req); got != "1.2.3.4" {
		t.Fatalf("expected left-most XFF entry, got %q", got)
	}
	// Single entry, no comma.
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("X-Forwarded-For", "9.9.9.9")
	if got := clientIP(req); got != "9.9.9.9" {
		t.Fatalf("expected 9.9.9.9, got %q", got)
	}
	// Falls back to RemoteAddr.
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	if got := clientIP(req); got == "" {
		t.Fatalf("expected RemoteAddr fallback, got empty")
	}
}

func TestPutInvalidContentLength(t *testing.T) {
	srv, _ := newTestServer(t, Config{MaxDocBytes: 64})
	req := httptest.NewRequest(http.MethodPut, "/doc/p1", strings.NewReader("x"))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Length", "notanumber")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for invalid content-length, got %d", rec.Code)
	}
}

func TestPutStreamExceedsLimit(t *testing.T) {
	// When Content-Length is absent, the MaxBytesReader catches oversized
	// bodies at read time.
	srv, _ := newTestServer(t, Config{MaxDocBytes: 4})
	req := httptest.NewRequest(http.MethodPut, "/doc/p1", strings.NewReader("too many bytes"))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.ContentLength = -1
	req.Header.Del("Content-Length")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", rec.Code)
	}
}
