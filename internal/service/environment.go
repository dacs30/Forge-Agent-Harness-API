package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/config"
	"haas/internal/platform/id"
	"haas/internal/platform/telemetry"
	"haas/internal/skill"
	"haas/internal/snapshot"
	"haas/internal/store"
)

var (
	ErrImageRequired       = errors.New("image is required when snapshot_id is not set")
	ErrImageNotAllowed     = errors.New("image not allowed")
	ErrInvalidCPU          = errors.New("cpu must be between 0.1 and 4")
	ErrInvalidMemory       = errors.New("memory_mb must be between 128 and 8192")
	ErrInvalidNetwork      = errors.New("network_policy must be none or full; egress-limited is unsupported")
	ErrCreateEnvironment   = errors.New("failed to create environment")
	ErrCreateContainer     = errors.New("failed to create container")
	ErrStartContainer      = errors.New("failed to start container")
	ErrEnvironmentCreating = errors.New("environment is being created; retry destroy after startup")
	ErrDeleteEnvironment   = errors.New("failed to delete environment")
	ErrUnknownSkills       = errors.New("unknown skills")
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

// UnknownSkillsError lists requested skill names that are not in the caller's
// library. It deliberately does not distinguish names owned by other users.
type UnknownSkillsError struct {
	Names []string
}

func (e UnknownSkillsError) Error() string {
	return fmt.Sprintf("unknown skills: %q", e.Names)
}

func (e UnknownSkillsError) Is(target error) bool {
	return target == ErrUnknownSkills
}

type EnvironmentService struct {
	store  store.Store
	engine engine.Engine
	logger *slog.Logger
	config *config.Config
}

func NewEnvironmentService(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config) *EnvironmentService {
	if logger == nil {
		logger = slog.Default()
	}
	return &EnvironmentService{store: s, engine: e, logger: logger, config: cfg}
}

type CreateEnvironmentInput struct {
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

// CreateEnvironmentResult is a provisioned environment plus any skills that
// could not be installed in it.
type CreateEnvironmentResult struct {
	*environment.Environment
	SkillFailures []skill.Failure
}

func (s *EnvironmentService) CreateEnvironment(ctx context.Context, tenantID, userID string, input CreateEnvironmentInput) (result *CreateEnvironmentResult, err error) {
	ctx, span := telemetry.Start(ctx, "service.provision")
	defer func() { telemetry.End(span, err) }()
	req := input

	if req.SnapshotID != "" {
		snap, err := s.store.GetSnapshot(ctx, req.SnapshotID, userID)
		if err != nil {
			if errors.Is(err, snapshot.ErrNotFound) {
				return nil, snapshot.ErrNotFound
			}
			return nil, fmt.Errorf("%w: %v", snapshot.ErrGet, err)
		}
		req.Image = snap.ImageRef()
	} else {
		if req.Image == "" {
			return nil, ErrImageRequired
		}
		if len(s.config.AllowedImages) > 0 && !imageAllowed(req.Image, s.config.AllowedImages) {
			return nil, ImageNotAllowedError{Image: req.Image}
		}
	}

	if req.CPU <= 0 {
		req.CPU = s.config.DefaultCPU
	}
	if req.MemoryMB <= 0 {
		req.MemoryMB = s.config.DefaultMemoryMB
	}
	if req.DiskMB <= 0 {
		req.DiskMB = s.config.DefaultDiskMB
	}
	if req.NetworkPolicy == "" {
		req.NetworkPolicy = s.config.DefaultNetworkPolicy
	}

	if math.IsNaN(req.CPU) || req.CPU < 0.1 || req.CPU > 4 {
		return nil, ErrInvalidCPU
	}
	if req.MemoryMB < 128 || req.MemoryMB > 8192 {
		return nil, ErrInvalidMemory
	}

	np := environment.NetworkPolicy(req.NetworkPolicy)
	if !np.Valid() {
		return nil, ErrInvalidNetwork
	}

	// Resolve an explicit selection before reserving quota or touching Docker.
	var selected []*skill.Skill
	if req.Skills != nil {
		if selected, err = s.selectSkills(ctx, userID, req.Skills); err != nil {
			return nil, err
		}
	}

	now := time.Now()
	defer func() { telemetry.Provision(ctx, now, err) }()
	env := &environment.Environment{
		ID:       id.New("env", 12),
		TenantID: tenantID,
		UserID:   userID,
		Spec: environment.Spec{
			Image:         req.Image,
			CPU:           req.CPU,
			MemoryMB:      req.MemoryMB,
			DiskMB:        req.DiskMB,
			NetworkPolicy: np,
			EnvVars:       req.EnvVars,
		},
		Status:     environment.StatusCreating,
		CreatedAt:  now,
		LastUsedAt: now,
		ExpiresAt:  now.Add(s.config.MaxLifetime),
	}

	if err := s.store.Admit(ctx, env, s.config.TenantQuota); err != nil {
		if errors.Is(err, environment.ErrQuotaExceeded) {
			return nil, err
		}
		s.logger.Error("failed to store environment", "error", err)
		return nil, fmt.Errorf("%w: %v", ErrCreateEnvironment, err)
	}

	containerID, err := s.engine.CreateContainer(ctx, env)
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		env.ContainerID = containerID
		if delErr := s.removeEnvironment(cleanupCtx, env); delErr != nil {
			s.logger.Error("failed to delete environment after container create failure", "error", delErr, "env_id", env.ID)
		}
		s.logger.Error("failed to create container", "error", err, "env_id", env.ID)
		return nil, fmt.Errorf("%w: %v", ErrCreateContainer, err)
	}

	env.ContainerID = containerID
	if err := s.engine.StartContainer(ctx, containerID); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if cleanupErr := s.removeEnvironment(cleanupCtx, env); cleanupErr != nil {
			s.logger.Error("failed to roll back environment", "error", cleanupErr, "env_id", env.ID)
		}
		s.logger.Error("failed to start container", "error", err, "env_id", env.ID)
		return nil, fmt.Errorf("%w: %v", ErrStartContainer, err)
	}

	// A failing skill should not block the environment from coming up, so
	// failures are logged and reported alongside the environment.
	var skillFailures []skill.Failure
	if req.Skills == nil {
		skillFailures = s.injectAllSkills(ctx, userID, containerID)
	} else {
		skillFailures = s.injectSkills(ctx, userID, containerID, selected)
	}
	result = &CreateEnvironmentResult{Environment: env, SkillFailures: skillFailures}

	env.Status = environment.StatusRunning
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := s.store.Update(persistCtx, env); err != nil {
		s.logger.Error("failed to update environment status to running", "error", err, "env_id", env.ID)
		// Preserve best-effort status updates for deployments without quotas.
		if s.config.TenantQuota == (environment.Quota{}) {
			return result, nil
		}
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer stop()
		if cleanupErr := s.removeEnvironment(cleanupCtx, env); cleanupErr != nil {
			s.logger.Error("failed to roll back environment", "error", cleanupErr, "env_id", env.ID)
		}
		return nil, fmt.Errorf("%w: %v", ErrCreateEnvironment, err)
	}

	return result, nil
}

// selectSkills resolves names against userID's library, ignoring duplicates.
// Any name that is not in the library fails the whole selection.
func (s *EnvironmentService) selectSkills(ctx context.Context, userID string, names []string) ([]*skill.Skill, error) {
	if len(names) == 0 {
		return nil, nil
	}
	skills, err := s.store.ListSkills(ctx, userID)
	if err != nil {
		s.logger.Error("failed to list skills for selection", "error", err, "user_id", userID)
		return nil, fmt.Errorf("%w: %v", skill.ErrList, err)
	}
	byName := make(map[string]*skill.Skill, len(skills))
	for _, sk := range skills {
		// ListSkills("") is unscoped, so check ownership here as well.
		if sk.UserID == userID {
			byName[sk.Name] = sk
		}
	}

	var selected []*skill.Skill
	var unknown []string
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if sk, ok := byName[name]; ok {
			selected = append(selected, sk)
		} else {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return nil, UnknownSkillsError{Names: unknown}
	}
	return selected, nil
}

// injectAllSkills installs every skill registered for userID.
func (s *EnvironmentService) injectAllSkills(ctx context.Context, userID, containerID string) []skill.Failure {
	skills, err := s.store.ListSkills(ctx, userID)
	if err != nil {
		s.logger.Error("failed to list skills for injection", "error", err, "user_id", userID)
		return []skill.Failure{{Reason: "failed to list registered skills; none were installed"}}
	}
	return s.injectSkills(ctx, userID, containerID, skills)
}

// injectSkills installs skills into the container's skills directory. It is
// best-effort: a failure on one skill is logged and reported, and the remaining
// skills (and the environment) proceed.
func (s *EnvironmentService) injectSkills(ctx context.Context, userID, containerID string, skills []*skill.Skill) []skill.Failure {
	var failures []skill.Failure
	for _, sk := range skills {
		archive, err := s.store.GetSkillArchive(ctx, sk.ID, userID)
		if err != nil {
			s.logger.Warn("failed to load skill archive, skipping", "error", err, "skill_id", sk.ID)
			failures = append(failures, skill.Failure{Name: sk.Name, Reason: "failed to load skill archive"})
			continue
		}
		destDir := sk.InstallDir(s.config.SkillsDir)
		if err := s.engine.ExtractArchive(ctx, containerID, destDir, bytes.NewReader(archive)); err != nil {
			s.logger.Warn("failed to inject skill, skipping", "error", err, "skill_id", sk.ID, "name", sk.Name)
			failures = append(failures, skill.Failure{Name: sk.Name, Reason: "failed to install skill into container"})
			continue
		}
	}
	return failures
}

func (s *EnvironmentService) DestroyEnvironment(ctx context.Context, id, userID string) error {
	env, err := s.store.Get(ctx, id, userID)
	if err != nil {
		if errors.Is(err, environment.ErrNotFound) {
			return environment.ErrNotFound
		}
		return fmt.Errorf("%w: %v", environment.ErrGet, err)
	}

	if env.Status == environment.StatusCreating {
		return ErrEnvironmentCreating
	}
	return s.removeEnvironment(ctx, env)
}

func (s *EnvironmentService) removeEnvironment(ctx context.Context, env *environment.Environment) (err error) {
	ctx, span := telemetry.Start(ctx, "service.cleanup")
	defer func() {
		if err != nil {
			telemetry.CleanupFailure(ctx)
		}
		telemetry.End(span, err)
	}()
	if env.ContainerID != "" {
		if err := s.engine.StopContainer(ctx, env.ContainerID); err != nil {
			s.logger.Error("failed to remove container", "error", err, "env_id", env.ID)
			// Preserve the container ID even if startup failed before the first update.
			pending := *env
			pending.Status = environment.StatusStopping
			pending.ExpiresAt = time.Now()
			retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if updateErr := s.store.Update(retryCtx, &pending); updateErr != nil {
				s.logger.Error("failed to schedule cleanup retry", "error", updateErr, "env_id", env.ID)
			}
			return fmt.Errorf("%w: %v", ErrDeleteEnvironment, err)
		}
	}

	if err := s.store.Delete(ctx, env.ID, env.UserID); err != nil {
		s.logger.Error("failed to delete environment record", "error", err, "env_id", env.ID)
		return fmt.Errorf("%w: %v", ErrDeleteEnvironment, err)
	}

	return nil
}

func imageAllowed(image string, allowlist []string) bool {
	for _, allowed := range allowlist {
		if image == allowed {
			return true
		}
	}
	return false
}
