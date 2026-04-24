package api

import (
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// Config holds runtime knobs needed by the HTTP layer.
type Config struct {
	MaxDocBytes int64
	CORSOrigin  string
	AdminToken  string
	Logger      *slog.Logger
}

// corsMiddleware adds permissive CORS headers and handles preflight.
// Clients carry no cookies, so no credentials are needed and "*" is
// safe for origin.
func corsMiddleware(origin string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Methods", "GET, HEAD, PUT, DELETE, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, If-Match, If-None-Match, Authorization")
			h.Set("Access-Control-Expose-Headers", "ETag, Last-Modified, X-Deleted")
			h.Set("Access-Control-Max-Age", "86400")
			if origin != "*" {
				h.Set("Vary", "Origin")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// statusRecorder captures the response status and byte count for
// logging.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
	wrote  bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.wrote {
		return
	}
	s.status = code
	s.wrote = true
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.wrote {
		s.WriteHeader(http.StatusOK)
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

// loggingMiddleware emits one structured log line per request. In info
// mode the path and id are included (they're not secrets but they are
// mildly sensitive — someone with the id can read the ciphertext,
// which is still useless without the key).
func loggingMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			logger.LogAttrs(r.Context(), slog.LevelInfo, "http",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rec.status),
				slog.Int64("bytes", rec.bytes),
				slog.Int64("dur_ms", time.Since(start).Milliseconds()),
				slog.String("remote", clientIP(r)),
			)
		})
	}
}

func clientIP(r *http.Request) string {
	// Prefer X-Forwarded-For's left-most entry when running behind a
	// trusted proxy; fall back to RemoteAddr otherwise. Operators who
	// don't trust the header can strip it at the proxy.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		for i, c := range xff {
			if c == ',' {
				return trimSpace(xff[:i])
			}
		}
		return trimSpace(xff)
	}
	return r.RemoteAddr
}

func trimSpace(s string) string {
	i, j := 0, len(s)
	for i < j && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	for j > i && (s[j-1] == ' ' || s[j-1] == '\t') {
		j--
	}
	return s[i:j]
}

// contentLengthOK rejects PUTs larger than the configured cap before
// we read the body. Clients MUST set Content-Length; we use
// http.MaxBytesReader as the authoritative guard inside the handler.
func contentLengthOK(r *http.Request, max int64) (ok bool, declared int64) {
	if cl := r.Header.Get("Content-Length"); cl != "" {
		n, err := strconv.ParseInt(cl, 10, 64)
		if err != nil {
			return false, 0
		}
		if n > max {
			return false, n
		}
		return true, n
	}
	return true, -1
}
