package lifecycle

import (
	"context"
	"fmt"
	"log/slog"

	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/store"
)

type containerInventory interface {
	Containers(context.Context) ([]engine.ContainerInfo, error)
	StopContainer(context.Context, string) error
}

// Reconcile runs exclusively before accepting requests or starting the reaper.
// Never infer ownership from an environment row or a Docker name alone.
func Reconcile(ctx context.Context, s store.Store, e containerInventory, sweepOrphans bool) error {
	envs, err := s.List(ctx, "")
	if err != nil {
		return fmt.Errorf("list environments: %w", err)
	}
	containers, err := e.Containers(ctx)
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	byID := make(map[string]engine.ContainerInfo, len(containers))
	for _, c := range containers {
		if c.ID == "" {
			return fmt.Errorf("empty container ID in inventory")
		}
		byID[c.ID] = c
	}
	// Preflight all references before making any changes. A mismatched owner
	// may indicate the wrong deployment configuration or database.
	rows := make(map[string]*environment.Environment, len(envs))
	for _, env := range envs {
		rows[env.ID] = env
		if c, ok := byID[env.ContainerID]; ok && (!c.Owned || c.EnvID != env.ID) {
			return fmt.Errorf("environment %s: cannot verify ownership of container %s", env.ID, c.ID)
		}
	}
	seen := make(map[string]bool)
	for _, c := range containers {
		if !c.Owned || c.EnvID == "" {
			continue
		}
		env := rows[c.EnvID]
		if seen[c.EnvID] || (env != nil && env.ContainerID != "" && env.ContainerID != c.ID) {
			return fmt.Errorf("conflicting container for environment %s", c.EnvID)
		}
		seen[c.EnvID] = true
		if env != nil && env.Status == environment.StatusRunning {
			switch c.State {
			case "running", "created", "exited", "dead":
			default:
				return fmt.Errorf("container %s: uncertain state %q", c.ID, c.State)
			}
		}
	}
	for _, c := range containers {
		if !c.Owned || c.EnvID == "" {
			continue
		}
		env := rows[c.EnvID]
		switch {
		case env == nil:
			if !sweepOrphans {
				slog.Warn("skipping orphan without explicit deployment ID", "container_id", c.ID)
				continue
			}
		case env.ContainerID == c.ID && env.Status == environment.StatusRunning && c.State == "running":
			delete(rows, env.ID)
			continue
		}
		// An interrupted create may not have persisted its container ID or
		// finished installing skills. Roll back rather than expose it as ready.
		if err := e.StopContainer(ctx, c.ID); err != nil {
			return fmt.Errorf("remove container %s: %w", c.ID, err)
		}
	}
	for _, env := range rows {
		if err := s.Delete(ctx, env.ID, env.UserID); err != nil {
			return fmt.Errorf("remove stale environment %s: %w", env.ID, err)
		}
		slog.Info("removed stale environment", "env_id", env.ID)
	}
	return nil
}
