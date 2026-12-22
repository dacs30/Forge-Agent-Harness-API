package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"

	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/platform/config"
	"haas/internal/platform/telemetry"
	"haas/internal/store"
)

var (
	ErrImageRequired       = errors.New("image is required when snapshot_id is not set")
	ErrImageNotAllowed     = errors.New("image not allowed")
	ErrInvalidCPU          = errors.New("cpu must be between 0.1 and 4")
	ErrInvalidMemory       = errors.New("memory_mb must be between 128 and 8192")
	ErrInvalidNetwork      = errors.New("network_policy must be none or full; egress-limited is unsupported")
	ErrGetEnvironment      = errors.New("failed to get environment")
	ErrListEnvironments    = errors.New("failed to list environments")
	ErrCreateEnvironment   = errors.New("failed to create environment")
	ErrCreateContainer     = errors.New("failed to create container")
	ErrStartContainer      = errors.New("failed to start container")
	ErrEnvironmentCreating = errors.New("environment is being created; retry destroy after startup")
	ErrDeleteEnvironment   = errors.New("failed to delete environment")
	ErrGetSnapshot         = errors.New("failed to get snapshot")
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
	*domain.Environment
	SkillFailures []domain.SkillFailure
}

func (s *EnvironmentService) CreateEnvironment(ctx context.Context, tenantID, userID string, input CreateEnvironmentInput) (result *CreateEnvironmentResult, err error) {
	ctx, span := telemetry.Start(ctx, "service.provision")
	defer func() { telemetry.End(span, err) }()
	req := input

	if req.SnapshotID != "" {
		snap, err := s.store.GetSnapshot(ctx, req.SnapshotID, userID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, store.ErrNotFound
			}
			return nil, fmt.Errorf("%w: %v", ErrGetSnapshot, err)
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

	np := domain.NetworkPolicy(req.NetworkPolicy)
	if !np.Valid() {
		return nil, ErrInvalidNetwork
	}

	// Resolve an explicit selection before reserving quota or touching Docker.
	var selected []*domain.Skill
	if req.Skills != nil {
		if selected, err = s.selectSkills(ctx, userID, req.Skills); err != nil {
			return nil, err
		}
	}

	now := time.Now()
	defer func() { telemetry.Provision(ctx, now, err) }()
	env := &domain.Environment{
		ID:       "env_" + strings.ReplaceAll(uuid.New().String(), "-", "")[:12],
		TenantID: tenantID,
		UserID:   userID,
		Spec: domain.EnvironmentSpec{
			Image:         req.Image,
			CPU:           req.CPU,
			MemoryMB:      req.MemoryMB,
			DiskMB:        req.DiskMB,
			NetworkPolicy: np,
			EnvVars:       req.EnvVars,
		},
		Status:     domain.StatusCreating,
		CreatedAt:  now,
		LastUsedAt: now,
		ExpiresAt:  now.Add(s.config.MaxLifetime),
	}

	if err := s.store.Admit(ctx, env, s.config.TenantQuota); err != nil {
		if errors.Is(err, store.ErrQuotaExceeded) {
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
	var skillFailures []domain.SkillFailure
	if req.Skills == nil {
		skillFailures = s.injectAllSkills(ctx, userID, containerID)
	} else {
		skillFailures = s.injectSkills(ctx, userID, containerID, selected)
	}
	result = &CreateEnvironmentResult{Environment: env, SkillFailures: skillFailures}

	env.Status = domain.StatusRunning
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := s.store.Update(persistCtx, env); err != nil {
		s.logger.Error("failed to update environment status to running", "error", err, "env_id", env.ID)
		// Preserve best-effort status updates for deployments without quotas.
		if s.config.TenantQuota == (domain.TenantQuota{}) {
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
func (s *EnvironmentService) selectSkills(ctx context.Context, userID string, names []string) ([]*domain.Skill, error) {
	if len(names) == 0 {
		return nil, nil
	}
	skills, err := s.store.ListSkills(ctx, userID)
	if err != nil {
		s.logger.Error("failed to list skills for selection", "error", err, "user_id", userID)
		return nil, fmt.Errorf("%w: %v", ErrListSkills, err)
	}
	byName := make(map[string]*domain.Skill, len(skills))
	for _, skill := range skills {
		// ListSkills("") is unscoped, so check ownership here as well.
		if skill.UserID == userID {
			byName[skill.Name] = skill
		}
	}

	var selected []*domain.Skill
	var unknown []string
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		if skill, ok := byName[name]; ok {
			selected = append(selected, skill)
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
func (s *EnvironmentService) injectAllSkills(ctx context.Context, userID, containerID string) []domain.SkillFailure {
	skills, err := s.store.ListSkills(ctx, userID)
	if err != nil {
		s.logger.Error("failed to list skills for injection", "error", err, "user_id", userID)
		return []domain.SkillFailure{{Reason: "failed to list registered skills; none were installed"}}
	}
	return s.injectSkills(ctx, userID, containerID, skills)
}

// injectSkills installs skills into the container's skills directory. It is
// best-effort: a failure on one skill is logged and reported, and the remaining
// skills (and the environment) proceed.
func (s *EnvironmentService) injectSkills(ctx context.Context, userID, containerID string, skills []*domain.Skill) []domain.SkillFailure {
	var failures []domain.SkillFailure
	for _, skill := range skills {
		archive, err := s.store.GetSkillArchive(ctx, skill.ID, userID)
		if err != nil {
			s.logger.Warn("failed to load skill archive, skipping", "error", err, "skill_id", skill.ID)
			failures = append(failures, domain.SkillFailure{Name: skill.Name, Reason: "failed to load skill archive"})
			continue
		}
		destDir := skill.InstallDir(s.config.SkillsDir)
		if err := s.engine.ExtractArchive(ctx, containerID, destDir, bytes.NewReader(archive)); err != nil {
			s.logger.Warn("failed to inject skill, skipping", "error", err, "skill_id", skill.ID, "name", skill.Name)
			failures = append(failures, domain.SkillFailure{Name: skill.Name, Reason: "failed to install skill into container"})
			continue
		}
	}
	return failures
}

func (s *EnvironmentService) DestroyEnvironment(ctx context.Context, id, userID string) error {
	env, err := s.store.Get(ctx, id, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.ErrNotFound
		}
		return fmt.Errorf("%w: %v", ErrGetEnvironment, err)
	}

	if env.Status == domain.StatusCreating {
		return ErrEnvironmentCreating
	}
	return s.removeEnvironment(ctx, env)
}

func (s *EnvironmentService) removeEnvironment(ctx context.Context, env *domain.Environment) (err error) {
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
			pending.Status = domain.StatusStopping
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

func (s *EnvironmentService) GetEnvironment(ctx context.Context, id, userID string) (*domain.Environment, error) {
	env, err := s.store.Get(ctx, id, userID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, store.ErrNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrGetEnvironment, err)
	}
	return env, nil
}

func (s *EnvironmentService) ListEnvironments(ctx context.Context, userID string) ([]*domain.Environment, error) {
	envs, err := s.store.List(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrListEnvironments, err)
	}
	return envs, nil
}

func (s *EnvironmentService) ListTenantEnvironments(ctx context.Context, tenantID string) ([]*domain.Environment, error) {
	envs, err := s.store.ListByTenant(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrListEnvironments, err)
	}
	return envs, nil
}

func imageAllowed(image string, allowlist []string) bool {
	for _, allowed := range allowlist {
		if image == allowed {
			return true
		}
	}
	return false
}
