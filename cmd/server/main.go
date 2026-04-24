// todarchy-server is a self-hostable sync relay for the todarchy app.
// It stores opaque, pre-encrypted blobs addressed by project id and
// serves them over a tiny HTTP API. It never sees plaintext.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/todarchy/todarchy-server/internal/api"
	"github.com/todarchy/todarchy-server/internal/store/sqlite"
)

func main() {
	cfg := loadConfig()
	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	if dir := filepath.Dir(cfg.DBPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			logger.Error("create db dir", "path", dir, "err", err)
			os.Exit(1)
		}
	}

	st, err := sqlite.Open(cfg.DBPath)
	if err != nil {
		logger.Error("open sqlite", "path", cfg.DBPath, "err", err)
		os.Exit(1)
	}
	defer st.Close()

	srv := api.New(api.Config{
		MaxDocBytes: cfg.MaxDocBytes,
		CORSOrigin:  cfg.CORSOrigin,
		AdminToken:  cfg.AdminToken,
		Logger:      logger,
	}, st)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
		// Bodies can be up to MaxDocBytes + headers; give a generous
		// read timeout so slow uploaders over mobile links don't get
		// cut off mid-PUT.
		ReadTimeout:  5 * time.Minute,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("listening",
			"addr", cfg.Addr,
			"db", cfg.DBPath,
			"max_doc_bytes", cfg.MaxDocBytes,
			"admin", cfg.AdminToken != "",
		)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http serve", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown", "err", err)
	}
}

type config struct {
	Addr         string
	DBPath       string
	MaxDocBytes  int64
	CORSOrigin   string
	AdminToken   string
	LogLevel     string
}

func loadConfig() config {
	return config{
		Addr:        env("TODARCHY_ADDR", ":8080"),
		DBPath:      env("TODARCHY_DB_PATH", "/data/todarchy.db"),
		MaxDocBytes: envInt64("TODARCHY_MAX_DOC_BYTES", 5*1024*1024),
		CORSOrigin:  env("TODARCHY_CORS_ORIGIN", "*"),
		AdminToken:  os.Getenv("TODARCHY_ADMIN_TOKEN"),
		LogLevel:    env("TODARCHY_LOG_LEVEL", "info"),
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt64(key string, def int64) int64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
}
