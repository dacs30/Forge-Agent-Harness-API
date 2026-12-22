package lifecycle

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/telemetry"
	"haas/internal/store"
)

// JobActivity reports whether an environment has unfinished background jobs.
type JobActivity interface {
	Active(ctx context.Context, env *environment.Environment) (bool, error)
}

type Reaper struct {
	jobs        JobActivity
	obs         *telemetry.Instruments
	store       store.Store
	engine      engine.Engine
	logger      *slog.Logger
	idleTimeout time.Duration
	maxLifetime time.Duration
	interval    time.Duration
	stopCh      chan struct{}
	wg          sync.WaitGroup
}

func NewReaper(s store.Store, e engine.Engine, l *slog.Logger, idleTimeout, maxLifetime time.Duration) *Reaper {
	return &Reaper{
		store:       s,
		engine:      e,
		logger:      l,
		idleTimeout: idleTimeout,
		maxLifetime: maxLifetime,
		interval:    30 * time.Second,
		stopCh:      make(chan struct{}),
	}
}

// WithTelemetry configures the reaper before Start.
func (r *Reaper) WithTelemetry(obs *telemetry.Instruments) *Reaper {
	r.obs = obs
	return r
}

// WithJobs keeps environments with unfinished jobs from being reaped as idle.
// Configure it before Start.
func (r *Reaper) WithJobs(jobs JobActivity) *Reaper {
	r.jobs = jobs
	return r
}

func (r *Reaper) Start() {
	r.wg.Add(1)
	defer r.wg.Done()

	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()

	r.logger.Info("reaper started", "interval", r.interval, "idle_timeout", r.idleTimeout, "max_lifetime", r.maxLifetime)

	for {
		select {
		case <-ticker.C:
			r.reap()
		case <-r.stopCh:
			r.logger.Info("reaper stopped")
			return
		}
	}
}

func (r *Reaper) Stop() {
	close(r.stopCh)
	r.wg.Wait()
}

func (r *Reaper) reap() {
	ctx, cancel := context.WithTimeout(r.obs.Context(context.Background()), 30*time.Second)
	defer cancel()
	ctx, span := telemetry.Start(ctx, "lifecycle.reap")
	defer span.End()

	expired, err := r.store.ListExpired(ctx)
	if err != nil {
		r.logger.Error("failed to list expired environments", "error", err)
		telemetry.CleanupFailure(ctx)
		return
	}

	reaped := 0
	for _, env := range expired {
		// Startup owns cleanup until it publishes a container ID or rolls back.
		if env.Status == environment.StatusCreating {
			continue
		}
		if r.reapOne(ctx, env) {
			reaped++
		}
	}
	if len(expired) > 0 {
		r.logger.Info("reaper cycle complete", "reaped", reaped)
	}
}

func (r *Reaper) reapOne(ctx context.Context, candidate *environment.Environment) bool {
	release := r.store.ClaimExpiry(candidate)
	if release == nil {
		return false
	}
	defer release()
	// A command may have finished since ListExpired returned.
	env, err := r.store.Get(ctx, candidate.ID, candidate.UserID)
	if err != nil {
		r.logger.Warn("cannot recheck expired environment", "error", err)
		return false
	}
	if env.ContainerID != candidate.ContainerID || env.Status != candidate.Status || (time.Now().Before(env.ExpiresAt) && time.Since(env.LastUsedAt) <= r.idleTimeout) {
		return false
	}
	if r.jobs != nil && env.Status == environment.StatusRunning && time.Now().Before(env.ExpiresAt) && r.keepForJobs(ctx, env) {
		return false
	}
	r.logger.Info("reaping expired environment",
		"env_id", env.ID,
		"last_used", env.LastUsedAt,
		"expires_at", env.ExpiresAt,
	)

	if env.ContainerID != "" {
		if err := (engine.Traced{Engine: r.engine}).StopContainer(ctx, env.ContainerID); err != nil {
			telemetry.CleanupFailure(ctx)
			r.logger.Warn("container removal failed; will retry next cycle", "error", err, "env_id", env.ID)
			return false
		}
	}

	if err := r.store.Delete(ctx, env.ID, ""); err != nil { // "" = admin bypass, cleans all tenants
		telemetry.CleanupFailure(ctx)
		r.logger.Error("failed to delete environment during reap", "error", err, "env_id", env.ID)
		return false
	}
	return true
}

// keepForJobs runs with the expiry claimed, so no job can start meanwhile.
func (r *Reaper) keepForJobs(ctx context.Context, env *environment.Environment) bool {
	active, err := r.jobs.Active(ctx, env)
	if err != nil {
		// Maximum lifetime still bounds an environment that cannot be checked.
		r.logger.Warn("cannot check jobs of idle environment; keeping it", "error", err, "env_id", env.ID)
		return true
	}
	if active {
		if err := r.store.Touch(ctx, env.ID, env.UserID); err != nil {
			r.logger.Warn("failed to record job activity", "error", err, "env_id", env.ID)
		}
		return true
	}
	// Observing that a job finished counts as use and restarts the idle period.
	latest, err := r.store.Get(ctx, env.ID, env.UserID)
	return err != nil || time.Since(latest.LastUsedAt) <= r.idleTimeout
}
