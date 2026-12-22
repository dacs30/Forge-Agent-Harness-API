package lifecycle

import (
	"context"
	"fmt"
	"log/slog"

	"haas/internal/environment"
)

// Container is a container as found at startup. Owned means that this deployment
// created it.
type Container struct {
	ID, EnvID, State string
	Owned            bool
}

type Inventory interface {
	Containers(context.Context) ([]Container, error)
	StopContainer(context.Context, string) error
}

// Reconcile makes records and containers agree after a restart. Any doubt is an
// error, which stops the server rather than remove the wrong container.
//
// It runs exclusively before accepting requests or starting the reaper.
// Never infer ownership from an environment row or a Docker name alone.
func Reconcile(ctx context.Context, envRepo environment.Repository, inventory Inventory, sweepOrphans bool) error {
	envs, err := envRepo.List(ctx, "")
	if err != nil {
		return fmt.Errorf("list environments: %w", err)
	}
	containers, err := inventory.Containers(ctx)
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	byID := make(map[string]Container, len(containers))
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
		if err := inventory.StopContainer(ctx, c.ID); err != nil {
			return fmt.Errorf("remove container %s: %w", c.ID, err)
		}
	}
	for _, env := range rows {
		if err := envRepo.Delete(ctx, env.ID, env.UserID); err != nil {
			return fmt.Errorf("remove stale environment %s: %w", env.ID, err)
		}
		slog.Info("removed stale environment", "env_id", env.ID)
	}
	return nil
}
