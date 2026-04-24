package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type purgeRequest struct {
	OlderThanDays int `json:"older_than_days"`
}

// handlePurge serves POST /admin/purge.
func (s *Server) handlePurge(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	var req purgeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.OlderThanDays <= 0 {
		writeError(w, r, http.StatusBadRequest, CodeBadRequest, "older_than_days must be > 0")
		return
	}
	cutoff := time.Now().Add(-time.Duration(req.OlderThanDays) * 24 * time.Hour)
	n, err := s.store.Purge(r.Context(), cutoff)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "store purge", "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "purge failed")
		return
	}
	w.Header().Set("X-Deleted", strconv.Itoa(n))
	w.WriteHeader(http.StatusNoContent)
}

// handleStats serves GET /admin/stats.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	if !s.authAdmin(w, r) {
		return
	}
	st, err := s.store.Stats(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "store stats", "err", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "stats failed")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(st)
}

// authAdmin checks the Authorization: Bearer <token> header against the
// configured admin token. Responds with 401 and returns false on
// mismatch. When no token is configured the caller should not have
// reached here — admin routes are only mounted when one is set.
func (s *Server) authAdmin(w http.ResponseWriter, r *http.Request) bool {
	if s.cfg.AdminToken == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "admin disabled")
		return false
	}
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) || secureEqual(h[len(prefix):], s.cfg.AdminToken) == false {
		writeError(w, r, http.StatusUnauthorized, CodeUnauthorized, "invalid admin token")
		return false
	}
	return true
}

// secureEqual is constant-time string compare that tolerates
// mismatched lengths.
func secureEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}
