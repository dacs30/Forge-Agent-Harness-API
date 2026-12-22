package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"haas/internal/environment"
	"haas/internal/platform/telemetry"
)

var (
	ErrCreating = errors.New("environment is being created; retry destroy after startup")
	ErrDelete   = errors.New("failed to delete environment")

	errContainer = errors.New("container was not removed")
)

// Destroy removes an environment at the request of its user.
func (s *Service) Destroy(ctx context.Context, id, userID string) error {
	env, err := s.envs.Get(ctx, id, userID)
	if err != nil {
		if errors.Is(err, environment.ErrNotFound) {
			return environment.ErrNotFound
		}
		return fmt.Errorf("%w: %v", environment.ErrGet, err)
	}
	if env.Status == environment.StatusCreating {
		return ErrCreating
	}
	return s.remove(ctx, env)
}

// remove removes env for good. If its container cannot be removed now, env stops
// being usable and the reaper retries.
func (s *Service) remove(ctx context.Context, env *environment.Environment) (err error) {
	ctx, span := telemetry.Start(ctx, "service.cleanup")
	defer func() {
		if err != nil {
			telemetry.CleanupFailure(ctx)
		}
		telemetry.End(span, err)
	}()
	err = removeEnvironment(ctx, s.envs, s.runtime, env)
	if err == nil {
		return nil
	}
	s.logger.Error("failed to remove environment", "error", err, "env_id", env.ID)
	if errors.Is(err, errContainer) {
		// Preserve the container ID even if startup failed before the first update.
		pending := *env
		pending.Status = environment.StatusStopping
		pending.ExpiresAt = time.Now()
		retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if updateErr := s.envs.Update(retryCtx, &pending); updateErr != nil {
			s.logger.Error("failed to schedule cleanup retry", "error", updateErr, "env_id", env.ID)
		}
	}
	return fmt.Errorf("%w: %v", ErrDelete, err)
}

// removeEnvironment removes the container before the record: the record is what
// lets a later attempt find the container. It returns errContainer if the
// container may still exist, and then leaves the record alone.
func removeEnvironment(ctx context.Context, envs environment.Repository, runtime Runtime, env *environment.Environment) error {
	if env.ContainerID != "" {
		if err := runtime.StopContainer(ctx, env.ContainerID); err != nil {
			return fmt.Errorf("%w: %w", errContainer, err)
		}
	}
	if err := envs.Delete(ctx, env.ID, env.UserID); err != nil {
		return fmt.Errorf("delete record: %w", err)
	}
	return nil
}
