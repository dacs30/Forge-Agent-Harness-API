// Package lifecycle creates environments and removes them: on request, when they
// expire, and at startup if they did not survive the restart.
package lifecycle

import (
	"context"
	"log/slog"
	"time"

	"haas/internal/environment"
	"haas/internal/skill"
	"haas/internal/snapshot"
)

// Runtime manages the containers of environments.
type Runtime interface {
	// CreateContainer creates a container per the environment spec, without
	// starting it. The ID can be set even if it fails.
	CreateContainer(ctx context.Context, env *environment.Environment) (containerID string, err error)
	StartContainer(ctx context.Context, containerID string) error
	// StopContainer stops and removes a container and its volumes.
	StopContainer(ctx context.Context, containerID string) error
}

// Settings are the operator's defaults and limits for new environments.
type Settings struct {
	DefaultCPU           float64
	DefaultMemoryMB      int64
	DefaultDiskMB        int64
	DefaultNetworkPolicy string
	AllowedImages        []string // empty = all
	MaxLifetime          time.Duration
	Quota                environment.Quota
}

type Service struct {
	envs      environment.Repository
	snapshots *snapshot.Service
	skills    *skill.Service
	runtime   Runtime
	logger    *slog.Logger
	settings  Settings
}

func NewService(envs environment.Repository, snapshots *snapshot.Service, skills *skill.Service, runtime Runtime, logger *slog.Logger, settings Settings) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{envs: envs, snapshots: snapshots, skills: skills, runtime: runtime, logger: logger, settings: settings}
}
