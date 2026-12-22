package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
	_ "modernc.org/sqlite"

	"haas/internal/api"
	"haas/internal/auth"
	"haas/internal/config"
	"haas/internal/engine"
	"haas/internal/lifecycle"
	"haas/internal/mcpserver"
	"haas/internal/service"
	"haas/internal/store"
	"haas/internal/telemetry"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	_ = godotenv.Load() // load .env if present; silently ignored in production

	cfg := config.Load()

	if len(cfg.APIKeys) == 0 {
		logger.Error("HAAS_API_KEYS is required but not set")
		os.Exit(1)
	}

	authMgr := auth.New(cfg.APIKeys)

	sweepOrphans := cfg.DeploymentID != ""
	appStore, err := openStore(cfg, logger)
	if err != nil {
		logger.Error("failed to open store", "error", err)
		os.Exit(1)
	}

	// Persist user/key mappings so environments survive server restarts.
	ctx := context.Background()
	for _, entry := range authMgr.Entries() {
		if err := appStore.BootstrapUser(ctx, entry.KeyHash, entry.UserID); err != nil {
			logger.Error("failed to bootstrap user", "error", err)
			os.Exit(1)
		}
	}

	eng, err := engine.NewDockerEngine(cfg, logger)
	if err != nil {
		logger.Error("failed to create docker engine", "error", err)
		os.Exit(1)
	}

	startupCtx, stopStartup := context.WithTimeout(ctx, 2*time.Minute)
	err = lifecycle.Reconcile(startupCtx, appStore, eng, sweepOrphans)
	stopStartup()
	if err != nil {
		logger.Error("startup reconciliation failed", "error", err)
		os.Exit(1)
	}
	obs, shutdown, err := telemetry.Configure(ctx, appStore.CountRunning)
	if err != nil {
		logger.Error("cannot configure telemetry")
		os.Exit(1)
	}
	defer func() {
		flush, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := shutdown(flush); err != nil {
			logger.Warn("telemetry flush failed")
		}
	}()
	reaper := lifecycle.NewReaper(appStore, eng, logger, cfg.IdleTimeout, cfg.MaxLifetime).
		WithTelemetry(obs).
		WithJobs(service.NewJobService(appStore, engine.Traced{Engine: eng}, logger, cfg))
	go reaper.Start()

	router := api.NewRouter(appStore, eng, logger, cfg, authMgr)

	// Resolve the URL the MCP server uses to call back into the REST API.
	// Defaults to localhost:<port> but can be overridden via HAAS_MCP_REST_URL
	// for containerised deployments where localhost doesn't reach the REST API.
	restURL := cfg.MCPRESTURL
	if restURL == "" {
		_, port, err := net.SplitHostPort(cfg.ListenAddr)
		if err != nil {
			logger.Error("invalid HAAS_LISTEN_ADDR", "addr", cfg.ListenAddr, "error", err)
			os.Exit(1)
		}
		restURL = "http://localhost:" + port
	}

	// Start the MCP server after a brief wait to let the REST API bind first.
	mcpSrv := mcpserver.New(restURL, cfg.APIKeys)
	go func() {
		logger.Info("starting MCP server (streamable HTTP)", "addr", cfg.MCPListenAddr, "rest_url", restURL)
		if err := mcpSrv.ServeStreamableHTTP(cfg.MCPListenAddr, cfg.APIKeys); err != nil {
			logger.Error("MCP server error", "error", err)
		}
	}()

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      router,
		BaseContext:  func(net.Listener) context.Context { return obs.Context(context.Background()) },
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // disabled for streaming
		IdleTimeout:  120 * time.Second,
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGTERM)

	go func() {
		logger.Info("starting server", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-done
	logger.Info("shutting down")

	reaper.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("shutdown error", "error", err)
	}
}

// openStore returns a Store backed by the database URL in cfg, or the in-memory
// store when HAAS_DB_URL is not set.
func openStore(cfg *config.Config, logger *slog.Logger) (store.Store, error) {
	if cfg.DBURL == "" {
		if cfg.DeploymentID == "" {
			cfg.DeploymentID = uuid.NewString()
		}
		logger.Info("using in-memory store (set HAAS_DB_URL for persistence)")
		return store.NewMemoryStore(cfg.IdleTimeout, cfg.MaxLifetime), nil

	}

	var driver, dsn string
	if strings.HasPrefix(cfg.DBURL, "postgres://") || strings.HasPrefix(cfg.DBURL, "postgresql://") {
		driver = "pgx"
		dsn = cfg.DBURL
		// Never log the URL: it can hold a password, also as a query parameter.
		pg, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, errors.New("HAAS_DB_URL is not a valid PostgreSQL URL")
		}
		logger.Info("using PostgreSQL store", "host", pg.Host, "database", pg.Database)
	} else {
		driver = "sqlite"
		dsn = strings.TrimPrefix(cfg.DBURL, "sqlite://")
		logger.Info("using SQLite store", "path", dsn)
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}

	s, err := store.NewSQLStore(db, driver, cfg.IdleTimeout, cfg.MaxLifetime)
	if err == nil && cfg.DeploymentID == "" {
		cfg.DeploymentID, err = s.DefaultDeploymentID()
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}
