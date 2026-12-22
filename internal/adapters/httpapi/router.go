package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/file"
	"haas/internal/platform/auth"
	"haas/internal/service"
	"haas/internal/skill"
	"haas/internal/snapshot"
	"haas/internal/store"
)

// Services are the use cases that the API exposes.
type Services struct {
	Lifecycle    *service.EnvironmentService // creates and destroys environments
	Environments *environment.Service
	Exec         *service.ExecService
	Jobs         *service.JobService
	Files        *file.Service
	Snapshots    *snapshot.Service
	Skills       *skill.Service

	// Interactive terminals still work on these directly.
	Store  store.Store
	Engine engine.Engine
}

func NewRouter(svc Services, logger *slog.Logger, authMgr *auth.Manager) http.Handler {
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

	envHandler := NewEnvironmentHandler(svc.Lifecycle, svc.Environments)
	execHandler := NewExecHandler(svc.Exec)
	execWSHandler := NewExecWSHandler(svc.Store, svc.Engine, logger)
	jobsHandler := NewJobsHandler(svc.Jobs)
	filesHandler := NewFilesHandler(svc.Files)
	snapshotHandler := NewSnapshotHandler(svc.Snapshots)
	skillsHandler := NewSkillsHandler(svc.Skills)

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
