package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"haas/internal/auth"
	"haas/internal/config"
	"haas/internal/engine"
	"haas/internal/service"
	"haas/internal/store"
)

func NewRouter(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config, authMgr *auth.Manager) http.Handler {
	r := chi.NewRouter()

	// Middleware stack
	r.Use(RequestIDMiddleware)
	r.Use(RecoveryMiddleware(logger))
	r.Use(LoggingMiddleware(logger))
	r.Use(middleware.RealIP)

	// Health check — no auth required
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	e = engine.Traced{Engine: e}
	envService := service.NewEnvironmentService(s, e, logger, cfg)
	envHandler := NewEnvironmentHandler(envService)
	execService := service.NewExecService(s, e, logger)
	execHandler := NewExecHandler(execService)
	execWSHandler := NewExecWSHandler(s, e, logger)
	jobsHandler := NewJobsHandler(service.NewJobService(s, e, logger, cfg))
	fileService := service.NewFileService(s, e, logger, cfg.MaxFileUploadMB<<20, cfg.MaxFileDownloadMB<<20)
	filesHandler := NewFilesHandler(fileService)
	snapshotService := service.NewSnapshotService(s, e, logger)
	snapshotHandler := NewSnapshotHandler(snapshotService)
	skillService := service.NewSkillService(s, e, logger, cfg.SkillsDir, cfg.MaxSkillMB<<20)
	skillsHandler := NewSkillsHandler(skillService)

	r.Route("/v1/environments", func(r chi.Router) {
		r.Use(authMgr.Middleware())
		r.Post("/", envHandler.Create)
		r.Get("/", envHandler.List)

		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", envHandler.Get)
			r.Delete("/", envHandler.Destroy)
			r.Post("/exec", execHandler.Exec)
			r.Get("/exec/ws", execWSHandler.ExecWS)

			r.Route("/jobs", func(r chi.Router) {
				r.Post("/", jobsHandler.Start)
				r.Get("/", jobsHandler.List)
				r.Get("/{jobID}", jobsHandler.Get)
				r.Get("/{jobID}/logs", jobsHandler.Logs)
				r.Post("/{jobID}/cancel", jobsHandler.Cancel)
			})

			r.Route("/files", func(r chi.Router) {
				r.Get("/", filesHandler.List)
				r.Get("/content", filesHandler.Read)
				r.Put("/content", filesHandler.Write)
			})

			r.Post("/snapshots", snapshotHandler.Create)
			r.Post("/skills", skillsHandler.InstallToEnv)
			r.Get("/skills", skillsHandler.ListInstalled)
		})
	})

	r.Route("/v1/snapshots", func(r chi.Router) {
		r.Use(authMgr.Middleware())
		r.Get("/", snapshotHandler.List)
		r.Get("/{id}", snapshotHandler.Get)
		r.Delete("/{id}", snapshotHandler.Delete)
	})

	r.Route("/v1/skills", func(r chi.Router) {
		r.Use(authMgr.Middleware())
		r.Post("/", skillsHandler.Register)
		r.Get("/", skillsHandler.List)
		r.Get("/{id}", skillsHandler.Get)
		r.Delete("/{id}", skillsHandler.Delete)
	})

	// Tenant-admin routes: return all environments/snapshots across every end-user
	// under the authenticated API key. Useful for service owners to inspect all
	// containers created by their users.
	r.Route("/v1/tenant", func(r chi.Router) {
		r.Use(authMgr.Middleware())
		r.Get("/environments", envHandler.ListTenant)
		r.Get("/snapshots", snapshotHandler.ListTenant)
		r.Get("/skills", skillsHandler.ListTenant)
	})

	return r
}
