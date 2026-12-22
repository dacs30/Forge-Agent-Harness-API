package app

import (
	"log/slog"
	"net/http"

	"haas/internal/adapters/httpapi"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/file"
	"haas/internal/job"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
	"haas/internal/service"
	"haas/internal/skill"
	"haas/internal/snapshot"
	"haas/internal/store"
)

// NewServices builds every use case on one store and container engine.
func NewServices(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config) httpapi.Services {
	e = engine.Traced{Engine: e}
	envs := environment.NewService(s, logger)
	return httpapi.Services{
		Lifecycle:    service.NewEnvironmentService(s, e, logger, cfg),
		Environments: envs,
		Execution:    execution.NewService(envs, e, logger),
		Jobs:         job.NewService(envs, s, e, logger, cfg.Jobs),
		Files:        file.NewService(envs, e, logger, cfg.MaxFileUploadMB<<20, cfg.MaxFileDownloadMB<<20),
		Snapshots:    snapshot.NewService(envs, s, e, logger),
		Skills:       skill.NewService(envs, s, e, logger, cfg.SkillsDir, cfg.MaxSkillMB<<20),
	}
}

// NewHandler returns the REST API over a store and container engine. Tests use
// it to run the API as the server does.
func NewHandler(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config, authMgr *auth.Manager) http.Handler {
	return httpapi.NewRouter(NewServices(s, e, logger, cfg), logger, authMgr)
}
