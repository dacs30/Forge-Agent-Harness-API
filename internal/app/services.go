package app

import (
	"log/slog"
	"net/http"

	"haas/internal/adapters/httpapi"
	"haas/internal/adapters/storage"
	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/file"
	"haas/internal/job"
	"haas/internal/lifecycle"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
	"haas/internal/skill"
	"haas/internal/snapshot"
)

// NewServices builds every use case on one store and container runtime.
func NewServices(s storage.Store, rt Runtime, logger *slog.Logger, cfg *config.Config) httpapi.Services {
	rt = traced{rt}
	envs := environment.NewService(s, logger)
	snapshots := snapshot.NewService(envs, s, rt, logger)
	skills := skill.NewService(envs, s, rt, logger, cfg.SkillsDir, cfg.MaxSkillMB<<20)
	return httpapi.Services{
		Lifecycle: lifecycle.NewService(s, snapshots, skills, rt, logger, lifecycle.Settings{
			DefaultCPU:           cfg.DefaultCPU,
			DefaultMemoryMB:      cfg.DefaultMemoryMB,
			DefaultDiskMB:        cfg.DefaultDiskMB,
			DefaultNetworkPolicy: cfg.DefaultNetworkPolicy,
			AllowedImages:        cfg.AllowedImages,
			MaxLifetime:          cfg.MaxLifetime,
			Quota:                cfg.TenantQuota,
		}),
		Environments: envs,
		Execution:    execution.NewService(envs, rt, logger),
		Jobs:         job.NewService(envs, s, rt, logger, cfg.Jobs),
		Files:        file.NewService(envs, rt, logger, cfg.MaxFileUploadMB<<20, cfg.MaxFileDownloadMB<<20),
		Snapshots:    snapshots,
		Skills:       skills,
	}
}

// NewHandler returns the REST API over a store and container runtime. Tests use
// it to run the API as the server does.
func NewHandler(s storage.Store, rt Runtime, logger *slog.Logger, cfg *config.Config, authMgr *auth.Manager) http.Handler {
	return httpapi.NewRouter(NewServices(s, rt, logger, cfg), logger, authMgr)
}
