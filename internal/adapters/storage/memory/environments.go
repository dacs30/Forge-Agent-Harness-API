package memory

import (
	"context"
	"time"

	"haas/internal/environment"
)

func (s *Store) Create(ctx context.Context, env *environment.Environment) error {
	return s.Admit(ctx, env, environment.Quota{})
}

func (s *Store) Admit(ctx context.Context, env *environment.Environment, q environment.Quota) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if q != (environment.Quota{}) {
		var u environment.Usage
		for _, e := range s.envs {
			if e.TenantID == env.TenantID {
				u.Environments++
				u.NanoCPU += int64(e.Spec.CPU * 1e9)
				u.MemoryMB += e.Spec.MemoryMB
			}
		}
		if err := u.Check(q, env.Spec); err != nil {
			return err
		}
	}
	s.envs[env.ID] = new(*env)
	return nil
}

// Get returns the environment by ID. If userID is non-empty, it must match env.UserID.
func (s *Store) Get(_ context.Context, id, userID string) (*environment.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	env, ok := s.envs[id]
	if !ok {
		return nil, environment.ErrNotFound
	}
	if userID != "" && env.UserID != userID {
		return nil, environment.ErrNotFound // do not reveal existence to other tenants
	}
	return new(*env), nil
}

func (s *Store) Touch(_ context.Context, id, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	env := s.envs[id]
	if env == nil || env.UserID != userID {
		return environment.ErrNotFound
	}
	if env.Status == environment.StatusRunning {
		env.LastUsedAt = time.Now()
	}
	return nil
}

func (s *Store) Update(_ context.Context, env *environment.Environment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.envs[env.ID]
	if !ok {
		return environment.ErrNotFound
	}
	if existing.UserID != env.UserID {
		return environment.ErrNotFound // do not reveal existence to other tenants
	}
	s.envs[env.ID] = new(*env)
	return nil
}

// Delete removes the environment by ID. If userID is non-empty, it must match env.UserID.
func (s *Store) Delete(_ context.Context, id, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	env, ok := s.envs[id]
	if !ok {
		return environment.ErrNotFound
	}
	if userID != "" && env.UserID != userID {
		return environment.ErrNotFound
	}
	delete(s.envs, id)
	delete(s.jobs, id)
	return nil
}

func (s *Store) CountRunning(context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int64
	for _, env := range s.envs {
		if env.Status == environment.StatusRunning {
			n++
		}
	}
	return n, nil
}

// List returns all environments. If userID is non-empty, only that user's environments are returned.
func (s *Store) List(_ context.Context, userID string) ([]*environment.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*environment.Environment, 0, len(s.envs))
	for _, env := range s.envs {
		if userID != "" && env.UserID != userID {
			continue
		}
		result = append(result, new(*env))
	}
	return result, nil
}

// ListByTenant returns all environments whose TenantID matches, spanning all end-users.
func (s *Store) ListByTenant(_ context.Context, tenantID string) ([]*environment.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*environment.Environment, 0, len(s.envs))
	for _, env := range s.envs {
		if env.TenantID == tenantID {
			result = append(result, new(*env))
		}
	}
	return result, nil
}

func (s *Store) ListExpired(_ context.Context) ([]*environment.Environment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	var expired []*environment.Environment
	for _, env := range s.envs {
		if env.Status == environment.StatusDestroyed || env.Status == environment.StatusStopped {
			continue
		}
		idleExpired := now.Sub(env.LastUsedAt) > s.idleTimeout
		lifetimeExpired := now.After(env.ExpiresAt)
		if idleExpired || lifetimeExpired {
			expired = append(expired, new(*env))
		}
	}
	return s.FilterIdle(expired), nil
}

// BootstrapUser is a no-op for the in-memory store.
func (s *Store) BootstrapUser(_ context.Context, _, _ string) error {
	return nil
}
