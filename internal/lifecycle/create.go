package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"haas/internal/environment"
	"haas/internal/platform/id"
	"haas/internal/platform/telemetry"
	"haas/internal/skill"
)

var (
	ErrImageRequired   = errors.New("image is required when snapshot_id is not set")
	ErrImageNotAllowed = errors.New("image not allowed")
	ErrInvalidCPU      = errors.New("cpu must be between 0.1 and 4")
	ErrInvalidMemory   = errors.New("memory_mb must be between 128 and 8192")
	ErrInvalidNetwork  = errors.New("network_policy must be none or full; egress-limited is unsupported")
	ErrCreate          = errors.New("failed to create environment")
	ErrCreateContainer = errors.New("failed to create container")
	ErrStartContainer  = errors.New("failed to start container")
)

type ImageNotAllowedError struct {
	Image string
}

func (e ImageNotAllowedError) Error() string {
	return "image not allowed: " + e.Image
}

func (e ImageNotAllowedError) Is(target error) bool {
	return target == ErrImageNotAllowed
}

type CreateRequest struct {
	Image         string
	CPU           float64
	MemoryMB      int64
	DiskMB        int64
	NetworkPolicy string
	EnvVars       map[string]string
	SnapshotID    string
	// Skills names the registered skills to install: nil installs all of them,
	// an empty non-nil slice installs none.
	Skills []string
}

// Created is a new environment plus any skills that could not be installed in it.
type Created struct {
	*environment.Environment
	SkillFailures []skill.Failure
}

// Create provisions an environment and returns it once it is running. If a step
// fails, the previous ones are rolled back.
func (s *Service) Create(ctx context.Context, tenantID, userID string, req CreateRequest) (result *Created, err error) {
	ctx, span := telemetry.Start(ctx, "service.provision")
	defer func() { telemetry.End(span, err) }()

	// Check everything before reserving quota or touching the runtime.
	spec, err := s.spec(ctx, userID, req)
	if err != nil {
		return nil, err
	}
	var selected []*skill.Skill
	if req.Skills != nil {
		if selected, err = s.skills.Select(ctx, userID, req.Skills); err != nil {
			return nil, err
		}
	}

	now := time.Now()
	defer func() { telemetry.Provision(ctx, now, err) }()
	env := &environment.Environment{
		ID:         id.New("env", 12),
		TenantID:   tenantID,
		UserID:     userID,
		Spec:       spec,
		Status:     environment.StatusCreating,
		CreatedAt:  now,
		LastUsedAt: now,
		ExpiresAt:  now.Add(s.settings.MaxLifetime),
	}
	if err := s.envs.Admit(ctx, env, s.settings.Quota); err != nil {
		if errors.Is(err, environment.ErrQuotaExceeded) {
			return nil, err
		}
		s.logger.Error("failed to store environment", "error", err)
		return nil, fmt.Errorf("%w: %v", ErrCreate, err)
	}

	env.ContainerID, err = s.runtime.CreateContainer(ctx, env)
	if err != nil {
		s.logger.Error("failed to create container", "error", err, "env_id", env.ID)
		s.rollBack(ctx, env)
		return nil, fmt.Errorf("%w: %v", ErrCreateContainer, err)
	}
	if err := s.runtime.StartContainer(ctx, env.ContainerID); err != nil {
		s.logger.Error("failed to start container", "error", err, "env_id", env.ID)
		s.rollBack(ctx, env)
		return nil, fmt.Errorf("%w: %v", ErrStartContainer, err)
	}

	// A failing skill does not block the environment from coming up.
	result = &Created{Environment: env}
	if req.Skills == nil {
		result.SkillFailures = s.skills.ProvisionAll(ctx, env.ContainerID, userID)
	} else {
		result.SkillFailures = s.skills.Provision(ctx, env.ContainerID, userID, selected)
	}

	env.Status = environment.StatusRunning
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := s.envs.Update(persistCtx, env); err != nil {
		s.logger.Error("failed to update environment status to running", "error", err, "env_id", env.ID)
		// Preserve best-effort status updates for deployments without quotas.
		if s.settings.Quota == (environment.Quota{}) {
			return result, nil
		}
		s.rollBack(ctx, env)
		return nil, fmt.Errorf("%w: %v", ErrCreate, err)
	}
	return result, nil
}

// spec applies the defaults and limits to a request.
func (s *Service) spec(ctx context.Context, userID string, req CreateRequest) (environment.Spec, error) {
	spec := environment.Spec{
		Image:         req.Image,
		CPU:           req.CPU,
		MemoryMB:      req.MemoryMB,
		DiskMB:        req.DiskMB,
		NetworkPolicy: environment.NetworkPolicy(req.NetworkPolicy),
		EnvVars:       req.EnvVars,
	}
	switch allowed := s.settings.AllowedImages; {
	case req.SnapshotID != "": // made from an image that was allowed
		snap, err := s.snapshots.Get(ctx, req.SnapshotID, userID)
		if err != nil {
			return spec, err
		}
		spec.Image = snap.ImageRef()
	case req.Image == "":
		return spec, ErrImageRequired
	case len(allowed) > 0 && !slices.Contains(allowed, req.Image):
		return spec, ImageNotAllowedError{Image: req.Image}
	}

	if spec.CPU <= 0 {
		spec.CPU = s.settings.DefaultCPU
	}
	if spec.MemoryMB <= 0 {
		spec.MemoryMB = s.settings.DefaultMemoryMB
	}
	if spec.DiskMB <= 0 {
		spec.DiskMB = s.settings.DefaultDiskMB
	}
	if spec.NetworkPolicy == "" {
		spec.NetworkPolicy = environment.NetworkPolicy(s.settings.DefaultNetworkPolicy)
	}

	switch {
	case math.IsNaN(spec.CPU) || spec.CPU < 0.1 || spec.CPU > 4:
		return spec, ErrInvalidCPU
	case spec.MemoryMB < 128 || spec.MemoryMB > 8192:
		return spec, ErrInvalidMemory
	case !spec.NetworkPolicy.Valid():
		return spec, ErrInvalidNetwork
	}
	return spec, nil
}

// rollBack removes an environment that did not come up, also if the client is
// gone. remove logs failures; the reaper or the next startup then cleans up.
func (s *Service) rollBack(ctx context.Context, env *environment.Environment) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = s.remove(ctx, env)
}
