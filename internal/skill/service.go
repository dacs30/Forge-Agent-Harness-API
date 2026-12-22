package skill

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"time"

	"haas/internal/environment"
	"haas/internal/platform/id"
)

var (
	ErrNameRequired    = errors.New("skill name is required")
	ErrInvalidName     = errors.New("invalid skill name")
	ErrInvalidArchive  = errors.New("invalid skill archive: expected a gzip-compressed tar")
	ErrMissingManifest = errors.New("skill archive must contain a top-level SKILL.md")
	ErrTooLarge        = errors.New("skill archive too large")
	ErrList            = errors.New("failed to list skills")
	ErrStore           = errors.New("failed to store skill")
	ErrDelete          = errors.New("failed to delete skill")
	ErrInstall         = errors.New("failed to install skill")
)

// A workload controls the skills directory, so listing it holds a bounded
// amount of memory: this much of each manifest, for this many skills.
const (
	maxFrontmatterBytes = 64 << 10
	maxInstalledSkills  = 1000
)

type Service struct {
	envs            *environment.Service
	repo            Repository
	runtime         Runtime
	logger          *slog.Logger
	skillsDir       string
	maxArchiveBytes int64
}

func NewService(envs *environment.Service, repo Repository, runtime Runtime, logger *slog.Logger, skillsDir string, maxArchiveBytes int64) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		envs:            envs,
		repo:            repo,
		runtime:         runtime,
		logger:          logger,
		skillsDir:       skillsDir,
		maxArchiveBytes: maxArchiveBytes,
	}
}

// Register validates a gzip-compressed tar of a skill directory and stores
// it (decompressed) under (userID, name), replacing any existing skill with the
// same name for that user.
func (s *Service) Register(ctx context.Context, tenantID, userID, name string, archive io.Reader) (*Skill, error) {
	if err := validateName(name); err != nil {
		return nil, err
	}

	tarBytes, err := s.decompressAndValidate(archive)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	skill := &Skill{
		ID:        id.New("skill", 12),
		TenantID:  tenantID,
		UserID:    userID,
		Name:      name,
		SizeBytes: int64(len(tarBytes)),
		CreatedAt: now,
		UpdatedAt: now,
	}

	if err := s.repo.UpsertSkill(ctx, skill, tarBytes); err != nil {
		s.logger.Error("failed to store skill", "error", err, "name", name)
		return nil, fmt.Errorf("%w: %v", ErrStore, err)
	}

	s.logger.Info("skill registered", "skill_id", skill.ID, "name", name)
	return skill, nil
}

// Install validates an archive and extracts it directly into a
// running container, without registering it in the tenant library.
func (s *Service) Install(ctx context.Context, envID, userID, name string, archive io.Reader) error {
	if err := validateName(name); err != nil {
		return err
	}

	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return err
	}

	tarBytes, err := s.decompressAndValidate(archive)
	if err != nil {
		return err
	}

	destDir := path.Join(s.skillsDir, name)
	if err := s.runtime.ExtractArchive(ctx, env.ContainerID, destDir, bytes.NewReader(tarBytes)); err != nil {
		s.logger.Error("failed to install skill into container", "error", err, "env_id", envID, "name", name)
		return fmt.Errorf("%w: %v", ErrInstall, err)
	}

	s.logger.Info("skill installed to environment", "env_id", envID, "name", name)
	return nil
}

// ListInstalled inspects the skills directory inside a running container
// and returns each installed skill with its SKILL.md frontmatter. It reflects
// what is actually present in the box — both auto-injected library skills and
// per-environment installs.
func (s *Service) ListInstalled(ctx context.Context, envID, userID string) ([]Installed, error) {
	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return nil, err
	}

	entries, err := s.runtime.ListFiles(ctx, env.ContainerID, s.skillsDir)
	if err != nil {
		// The skills directory may not exist yet (no skills installed). Treat as empty.
		return []Installed{}, nil
	}

	installed := []Installed{}
	for _, entry := range entries {
		if !entry.IsDir {
			continue
		}
		if len(installed) == maxInstalledSkills {
			s.logger.Warn("too many installed skills; listing is incomplete", "env_id", env.ID)
			break
		}
		dir := path.Join(s.skillsDir, entry.Name)
		manifest, err := s.runtime.ReadFile(ctx, env.ContainerID, path.Join(dir, manifestName), s.maxArchiveBytes)
		if errors.Is(err, environment.ErrHelperUnavailable) {
			return nil, err // do not report that nothing is installed
		}
		if err != nil {
			continue // directory without a SKILL.md is not a skill
		}
		data, err := io.ReadAll(io.LimitReader(manifest, maxFrontmatterBytes))
		manifest.Close()
		if err != nil {
			continue
		}
		name, description := parseFrontmatter(data)
		if name == "" {
			name = entry.Name
		}
		installed = append(installed, Installed{
			Name:        name,
			Description: description,
			Path:        dir,
		})
	}
	return installed, nil
}

func (s *Service) List(ctx context.Context, userID string) ([]*Skill, error) {
	skills, err := s.repo.ListSkills(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	return skills, nil
}

func (s *Service) Get(ctx context.Context, id, userID string) (*Skill, error) {
	skill, err := s.repo.GetSkill(ctx, id, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("failed to get skill: %v", err)
	}
	return skill, nil
}

func (s *Service) ListTenant(ctx context.Context, tenantID string) ([]*Skill, error) {
	skills, err := s.repo.ListSkillsByTenant(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	return skills, nil
}

func (s *Service) Delete(ctx context.Context, id, userID string) error {
	if err := s.repo.DeleteSkill(ctx, id, userID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("%w: %v", ErrDelete, err)
	}
	s.logger.Info("skill deleted", "skill_id", id)
	return nil
}
