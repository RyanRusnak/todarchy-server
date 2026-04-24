package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Error codes exposed to clients. Kept stable — clients may branch on
// them. New codes may be added; existing ones must not be renamed.
const (
	CodeMalformedID   = "malformed_id"
	CodeDocTooLarge   = "doc_too_large"
	CodeETagMismatch  = "etag_mismatch"
	CodeNotFound      = "not_found"
	CodeUnsupported   = "unsupported_media_type"
	CodeUnauthorized  = "unauthorized"
	CodeBadRequest    = "bad_request"
	CodeInternal      = "internal"
)

type errorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(errorBody{Error: code, Message: msg}); err != nil {
		slog.DebugContext(r.Context(), "write error body", "err", err)
	}
}
