package app

import (
	"log/slog"
	"net/http"

	"haas/internal/adapters/httpapi"
	"haas/internal/engine"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
	"haas/internal/service"
	"haas/internal/store"
)

// NewServices builds every use case on one store and container engine.
func NewServices(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config) httpapi.Services {
	e = engine.Traced{Engine: e}
	return httpapi.Services{
		Environments: service.NewEnvironmentService(s, e, logger, cfg),
		Exec:         service.NewExecService(s, e, logger),
		Jobs:         service.NewJobService(s, e, logger, cfg),
		Files:        service.NewFileService(s, e, logger, cfg.MaxFileUploadMB<<20, cfg.MaxFileDownloadMB<<20),
		Snapshots:    service.NewSnapshotService(s, e, logger),
		Skills:       service.NewSkillService(s, e, logger, cfg.SkillsDir, cfg.MaxSkillMB<<20),
		Store:        s,
		Engine:       e,
	}
}

// NewHandler returns the REST API over a store and container engine. Tests use
// it to run the API as the server does.
func NewHandler(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config, authMgr *auth.Manager) http.Handler {
	return httpapi.NewRouter(NewServices(s, e, logger, cfg), logger, authMgr)
}
