package environment

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

var (
	ErrNotRunning = errors.New("environment is not running")
	ErrGet        = errors.New("failed to get environment")
	ErrList       = errors.New("failed to list environments")

	// ErrHelperUnavailable means that this server cannot run its helper inside
	// containers, which reading files and running jobs need.
	ErrHelperUnavailable = errors.New("no container helper for this platform; build the server with make build and use a linux/amd64 or linux/arm64 Docker daemon")
)

// Service finds environments on behalf of a user. Package lifecycle creates and
// removes them.
type Service struct {
	repo   Repository
	logger *slog.Logger
}

func NewService(repo Repository, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{repo: repo, logger: logger}
}

func (s *Service) Get(ctx context.Context, id, userID string) (*Environment, error) {
	env, err := s.repo.Get(ctx, id, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGet, err)
	}
	return env, nil
}

// Running returns an environment that can be worked in, or ErrNotRunning.
func (s *Service) Running(ctx context.Context, id, userID string) (*Environment, error) {
	env, err := s.Get(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	if env.Status != StatusRunning {
		return nil, ErrNotRunning
	}
	return env, nil
}

// Use protects env from idle expiry until release is called. It fails with
// ErrNotRunning if env is being removed.
func (s *Service) Use(env *Environment) (release func(), err error) {
	if release = s.repo.BeginCommand(env.ID); release == nil {
		return nil, ErrNotRunning
	}
	return release, nil
}

// Touch records that env was used now. Failing to do so only shortens its idle
// period, so the error is logged and not returned.
func (s *Service) Touch(ctx context.Context, env *Environment) {
	if err := s.repo.Touch(ctx, env.ID, env.UserID); err != nil {
		s.logger.Error("failed to update environment last used time", "error", err, "env_id", env.ID)
	}
}

func (s *Service) List(ctx context.Context, userID string) ([]*Environment, error) {
	envs, err := s.repo.List(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	return envs, nil
}

// ListTenant returns the environments of all end-users of a tenant.
func (s *Service) ListTenant(ctx context.Context, tenantID string) ([]*Environment, error) {
	envs, err := s.repo.ListByTenant(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	return envs, nil
}
