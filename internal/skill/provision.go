package skill

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

var ErrUnknown = errors.New("unknown skills")

// UnknownError lists requested skill names that are not in the caller's
// library. It deliberately does not distinguish names owned by other users.
type UnknownError struct {
	Names []string
}

func (e UnknownError) Error() string {
	return fmt.Sprintf("unknown skills: %q", e.Names)
}

func (e UnknownError) Is(target error) bool {
	return target == ErrUnknown
}

// Select resolves names against userID's library, ignoring duplicates.
// Any name that is not in the library fails the whole selection.
func (s *Service) Select(ctx context.Context, userID string, names []string) ([]*Skill, error) {
	if len(names) == 0 {
		return nil, nil
	}
	skills, err := s.repo.ListSkills(ctx, userID)
	if err != nil {
		s.logger.Error("failed to list skills for selection", "error", err, "user_id", userID)
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	byName := make(map[string]*Skill, len(skills))
	for _, sk := range skills {
		// ListSkills("") is unscoped, so check ownership here as well.
		if sk.UserID == userID {
			byName[sk.Name] = sk
		}
	}

	var selected []*Skill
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
		return nil, UnknownError{Names: unknown}
	}
	return selected, nil
}

// ProvisionAll installs every skill registered for userID in a new container.
func (s *Service) ProvisionAll(ctx context.Context, containerID, userID string) []Failure {
	skills, err := s.repo.ListSkills(ctx, userID)
	if err != nil {
		s.logger.Error("failed to list skills for injection", "error", err, "user_id", userID)
		return []Failure{{Reason: "failed to list registered skills; none were installed"}}
	}
	return s.Provision(ctx, containerID, userID, skills)
}

// Provision installs skills in a new container, whose environment is not running
// yet. It is best-effort: a failure on one skill is logged and reported, and the
// remaining skills (and the environment) proceed.
func (s *Service) Provision(ctx context.Context, containerID, userID string, skills []*Skill) []Failure {
	var failures []Failure
	for _, sk := range skills {
		archive, err := s.repo.GetSkillArchive(ctx, sk.ID, userID)
		if err != nil {
			s.logger.Warn("failed to load skill archive, skipping", "error", err, "skill_id", sk.ID)
			failures = append(failures, Failure{Name: sk.Name, Reason: "failed to load skill archive"})
			continue
		}
		destDir := sk.InstallDir(s.skillsDir)
		if err := s.runtime.ExtractArchive(ctx, containerID, destDir, bytes.NewReader(archive)); err != nil {
			s.logger.Warn("failed to inject skill, skipping", "error", err, "skill_id", sk.ID, "name", sk.Name)
			failures = append(failures, Failure{Name: sk.Name, Reason: "failed to install skill into container"})
			continue
		}
	}
	return failures
}
