package skill

import (
	"context"
	"errors"
	"io"

	"haas/internal/file"
)

var ErrNotFound = errors.New("skill not found")

// Repository stores each user's skill library.
type Repository interface {
	// UpsertSkill inserts or replaces the skill identified by (userID, skill.Name),
	// storing the (uncompressed tar) archive bytes alongside the metadata.
	UpsertSkill(ctx context.Context, skill *Skill, archive []byte) error
	GetSkill(ctx context.Context, id, userID string) (*Skill, error)
	// GetSkillArchive returns the stored tar archive bytes for a skill.
	GetSkillArchive(ctx context.Context, id, userID string) ([]byte, error)
	ListSkills(ctx context.Context, userID string) ([]*Skill, error)
	DeleteSkill(ctx context.Context, id, userID string) error
	// ListSkillsByTenant returns the skills of all end-users of a tenant.
	ListSkillsByTenant(ctx context.Context, tenantID string) ([]*Skill, error)
}

// Runtime installs and finds skills in a container.
type Runtime interface {
	// ExtractArchive extracts an uncompressed tar stream into destDir, creating
	// destDir if it does not exist.
	ExtractArchive(ctx context.Context, containerID, destDir string, tarStream io.Reader) error
	ListFiles(ctx context.Context, containerID, path string) ([]file.Info, error)
	ReadFile(ctx context.Context, containerID, path string, maxBytes int64) (io.ReadCloser, error)
}
