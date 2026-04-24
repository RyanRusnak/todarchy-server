// Package api hosts the HTTP handlers, middleware, and router wiring
// for the todarchy-server relay. The server stays deliberately thin:
// routes + validation + a Store interface.
package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/todarchy/todarchy-server/internal/store"
)

// Server bundles the router, store, and config for the HTTP API.
type Server struct {
	cfg    Config
	store  store.Store
	logger *slog.Logger
	mux    http.Handler
}

// New constructs the HTTP server.
func New(cfg Config, s store.Store) *Server {
	if cfg.CORSOrigin == "" {
		cfg.CORSOrigin = "*"
	}
	if cfg.MaxDocBytes <= 0 {
		cfg.MaxDocBytes = 5 * 1024 * 1024
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	srv := &Server{cfg: cfg, store: s, logger: logger}
	srv.mux = srv.buildRouter()
	return srv
}

// ServeHTTP makes Server satisfy http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) buildRouter() http.Handler {
	r := chi.NewRouter()
	r.Use(loggingMiddleware(s.logger))
	r.Use(corsMiddleware(s.cfg.CORSOrigin))

	r.Get("/healthz", s.handleHealthz)

	r.Route("/doc/{id}", func(r chi.Router) {
		r.Get("/", s.handleGetDoc)
		r.Head("/", s.handleGetDoc) // same handler; body write skipped for HEAD
		r.Put("/", s.handlePutDoc)
		r.Delete("/", s.handleDeleteDoc)
	})

	if s.cfg.AdminToken != "" {
		r.Route("/admin", func(r chi.Router) {
			r.Post("/purge", s.handlePurge)
			r.Get("/stats", s.handleStats)
		})
	}

	return r
}
