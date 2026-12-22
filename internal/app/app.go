// Package app connects the parts of the HaaS server and runs them. It is the
// only package that knows which adapters are in use.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"haas/internal/adapters/docker"
	"haas/internal/adapters/httpapi"
	"haas/internal/adapters/mcpserver"
	"haas/internal/lifecycle"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
	"haas/internal/platform/telemetry"
)

// Run starts the REST API, the MCP server and the reaper, and serves until ctx
// is cancelled or the REST API fails.
func Run(ctx context.Context, cfg *config.Config, logger *slog.Logger) error {
	if len(cfg.APIKeys) == 0 {
		return errors.New("HAAS_API_KEYS is required but not set")
	}
	authMgr := auth.New(cfg.APIKeys)

	restURL, err := mcpRESTURL(cfg)
	if err != nil {
		return err
	}

	// openStore fills in a default ID, which must not enable orphan removal.
	sweepOrphans := cfg.DeploymentID != ""
	appStore, err := openStore(cfg, logger)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	// Persist user/key mappings so environments survive server restarts.
	for _, entry := range authMgr.Entries() {
		if err := appStore.BootstrapUser(ctx, entry.KeyHash, entry.UserID); err != nil {
			return fmt.Errorf("bootstrap user: %w", err)
		}
	}

	eng, err := docker.New(cfg, logger)
	if err != nil {
		return fmt.Errorf("create docker engine: %w", err)
	}

	startupCtx, stopStartup := context.WithTimeout(ctx, 2*time.Minute)
	err = lifecycle.Reconcile(startupCtx, appStore, eng, sweepOrphans)
	stopStartup()
	if err != nil {
		return fmt.Errorf("startup reconciliation: %w", err)
	}

	obs, shutdown, err := telemetry.Configure(context.WithoutCancel(ctx), appStore.CountRunning)
	if err != nil {
		return errors.New("cannot configure telemetry") // the cause can hold exporter settings
	}
	defer func() {
		flush, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := shutdown(flush); err != nil {
			logger.Warn("telemetry flush failed")
		}
	}()

	services := NewServices(appStore, eng, logger, cfg)
	reaper := lifecycle.NewReaper(appStore, traced{eng}, logger, cfg.IdleTimeout, cfg.MaxLifetime).
		WithTelemetry(obs).
		WithJobs(services.Jobs)
	go reaper.Start()

	mcpSrv := mcpserver.New(restURL, cfg.APIKeys)
	go func() {
		logger.Info("starting MCP server (streamable HTTP)", "addr", cfg.MCPListenAddr, "rest_url", restURL)
		if err := mcpSrv.ServeStreamableHTTP(cfg.MCPListenAddr, cfg.APIKeys); err != nil {
			logger.Error("MCP server error", "error", err)
		}
	}()

	srv := &http.Server{
		Addr:         cfg.ListenAddr,
		Handler:      httpapi.NewRouter(services, logger, authMgr),
		BaseContext:  func(net.Listener) context.Context { return obs.Context(context.Background()) },
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // disabled for streaming
		IdleTimeout:  120 * time.Second,
	}
	failed := make(chan error, 1)
	go func() {
		logger.Info("starting server", "addr", cfg.ListenAddr)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()

	select {
	case err := <-failed:
		return fmt.Errorf("serve REST API: %w", err)
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	reaper.Stop()

	stopCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(stopCtx); err != nil {
		logger.Error("shutdown error", "error", err)
	}
	return nil
}

// mcpRESTURL is where the MCP server reaches the REST API. It defaults to
// localhost and can be set with HAAS_MCP_REST_URL for containerised deployments
// where localhost doesn't reach the REST API.
func mcpRESTURL(cfg *config.Config) (string, error) {
	if cfg.MCPRESTURL != "" {
		return cfg.MCPRESTURL, nil
	}
	_, port, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return "", fmt.Errorf("invalid HAAS_LISTEN_ADDR %q: %w", cfg.ListenAddr, err)
	}
	return "http://localhost:" + port, nil
}
