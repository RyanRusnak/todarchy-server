package api

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/todarchy/todarchy-server/internal/store"
)

// idPattern matches ^[A-Za-z0-9_\-]{1,64}$ as specified in the wire
// protocol. Validated on every request to prevent path traversal and
// oversized-key games.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)

func validateID(id string) bool {
	return idPattern.MatchString(id)
}

// handleGetDoc serves GET /doc/:id.
func (s *Server) handleGetDoc(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !validateID(id) {
		writeError(w, r, http.StatusBadRequest, CodeMalformedID, "id must match ^[A-Za-z0-9_-]{1,64}$")
		return
	}
	doc, err := s.store.Get(r.Context(), id)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "store get", "id", id, "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "store error")
		return
	}
	if doc == nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "no such doc")
		return
	}
	h := w.Header()
	h.Set("ETag", doc.ETag)
	h.Set("Last-Modified", doc.UpdatedAt.UTC().Format(http.TimeFormat))
	if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, doc.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(doc.Blob)
}

// handlePutDoc serves PUT /doc/:id.
func (s *Server) handlePutDoc(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !validateID(id) {
		writeError(w, r, http.StatusBadRequest, CodeMalformedID, "id must match ^[A-Za-z0-9_-]{1,64}$")
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "" && !isOctetStream(ct) {
		writeError(w, r, http.StatusUnsupportedMediaType, CodeUnsupported,
			"Content-Type must be application/octet-stream")
		return
	}
	if ok, _ := contentLengthOK(r, s.cfg.MaxDocBytes); !ok {
		writeError(w, r, http.StatusRequestEntityTooLarge, CodeDocTooLarge,
			"body exceeds max size")
		return
	}

	body := http.MaxBytesReader(w, r.Body, s.cfg.MaxDocBytes)
	defer body.Close()
	blob, err := io.ReadAll(body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodeDocTooLarge,
				"body exceeds max size")
			return
		}
		writeError(w, r, http.StatusBadRequest, CodeBadRequest, "read body: "+err.Error())
		return
	}

	var ifMatch *string
	if v := r.Header.Get("If-Match"); v != "" {
		val := v
		ifMatch = &val
	}

	doc, err := s.store.Put(r.Context(), id, blob, ifMatch)
	if err != nil {
		if errors.Is(err, store.ErrETagMismatch) {
			writeError(w, r, http.StatusPreconditionFailed, CodeETagMismatch,
				"If-Match did not match current etag")
			return
		}
		s.logger.ErrorContext(r.Context(), "store put", "id", id, "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "store error")
		return
	}
	h := w.Header()
	h.Set("ETag", doc.ETag)
	h.Set("Last-Modified", doc.UpdatedAt.UTC().Format(http.TimeFormat))
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteDoc serves DELETE /doc/:id. Always returns 204 on valid
// ids — deleting a missing doc is a no-op, which is friendlier for
// clients retrying after partial failures.
func (s *Server) handleDeleteDoc(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !validateID(id) {
		writeError(w, r, http.StatusBadRequest, CodeMalformedID, "id must match ^[A-Za-z0-9_-]{1,64}$")
		return
	}
	if err := s.store.Delete(r.Context(), id); err != nil {
		s.logger.ErrorContext(r.Context(), "store delete", "id", id, "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "store error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHealthz serves GET /healthz.
func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// isOctetStream returns true for application/octet-stream possibly
// followed by parameters, case-insensitive.
func isOctetStream(ct string) bool {
	// Trim parameters and whitespace without pulling in mime.ParseMediaType.
	if i := strings.Index(ct, ";"); i >= 0 {
		ct = ct[:i]
	}
	return strings.EqualFold(strings.TrimSpace(ct), "application/octet-stream")
}

// etagMatches returns true if any of the comma-separated ETags in the
// If-None-Match / If-Match header equals want. A literal "*" always
// matches. Weak ETags (prefixed with W/) are compared loosely — the
// server only produces strong ETags, so this only matters for clients
// that re-send a weak variant.
func etagMatches(header, want string) bool {
	header = strings.TrimSpace(header)
	if header == "*" {
		return true
	}
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		p = strings.TrimPrefix(p, "W/")
		if p == want {
			return true
		}
	}
	return false
}
