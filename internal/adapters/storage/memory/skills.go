package memory

import (
	"context"

	"haas/internal/domain"
	"haas/internal/store"
)

// UpsertSkill inserts a new skill or, when one with the same (userID, name)
// already exists, replaces its archive in place while preserving the original
// ID and CreatedAt.
func (s *Store) UpsertSkill(_ context.Context, skill *domain.Skill, archive []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.skills {
		if rec.skill.UserID == skill.UserID && rec.skill.Name == skill.Name {
			rec.skill.SizeBytes = skill.SizeBytes
			rec.skill.UpdatedAt = skill.UpdatedAt
			rec.archive = archive
			// Reflect the persisted identity back to the caller.
			skill.ID = rec.skill.ID
			skill.CreatedAt = rec.skill.CreatedAt
			return nil
		}
	}
	stored := *skill
	s.skills[skill.ID] = &skillRecord{skill: &stored, archive: archive}
	return nil
}

func (s *Store) GetSkill(_ context.Context, id, userID string) (*domain.Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.skills[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if userID != "" && rec.skill.UserID != userID {
		return nil, store.ErrNotFound
	}
	return rec.skill, nil
}

func (s *Store) GetSkillArchive(_ context.Context, id, userID string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.skills[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if userID != "" && rec.skill.UserID != userID {
		return nil, store.ErrNotFound
	}
	return rec.archive, nil
}

func (s *Store) ListSkills(_ context.Context, userID string) ([]*domain.Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*domain.Skill, 0, len(s.skills))
	for _, rec := range s.skills {
		if userID != "" && rec.skill.UserID != userID {
			continue
		}
		result = append(result, rec.skill)
	}
	return result, nil
}

func (s *Store) DeleteSkill(_ context.Context, id, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.skills[id]
	if !ok {
		return store.ErrNotFound
	}
	if userID != "" && rec.skill.UserID != userID {
		return store.ErrNotFound
	}
	delete(s.skills, id)
	return nil
}

// ListSkillsByTenant returns all skills whose TenantID matches, spanning all end-users.
func (s *Store) ListSkillsByTenant(_ context.Context, tenantID string) ([]*domain.Skill, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*domain.Skill, 0, len(s.skills))
	for _, rec := range s.skills {
		if rec.skill.TenantID == tenantID {
			result = append(result, rec.skill)
		}
	}
	return result, nil
}
