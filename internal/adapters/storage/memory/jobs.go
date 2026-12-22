package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"haas/internal/domain"
	"haas/internal/environment"
	"haas/internal/store"
)

func copyJob(j *domain.Job) *domain.Job {
	c := *j
	c.Command = slices.Clone(j.Command)
	return &c
}

func (s *Store) CreateJob(_ context.Context, job *domain.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if env := s.envs[job.EnvironmentID]; env == nil || env.Status != environment.StatusRunning {
		return environment.ErrNotFound
	}
	if s.jobs[job.EnvironmentID] == nil {
		s.jobs[job.EnvironmentID] = make(map[string]*domain.Job)
	}
	s.jobs[job.EnvironmentID][job.ID] = copyJob(job)
	return nil
}

func (s *Store) GetJob(_ context.Context, envID, id string) (*domain.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	job := s.jobs[envID][id]
	if job == nil {
		return nil, store.ErrJobNotFound
	}
	return copyJob(job), nil
}

func (s *Store) ListJobs(_ context.Context, envID string) ([]*domain.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	jobs := make([]*domain.Job, 0, len(s.jobs[envID]))
	for _, job := range s.jobs[envID] {
		jobs = append(jobs, copyJob(job))
	}
	slices.SortFunc(jobs, func(a, b *domain.Job) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	return jobs, nil
}

func (s *Store) updateJob(envID, id string, update func(*domain.Job)) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job := s.jobs[envID][id]
	if job == nil || job.State.Terminal() {
		return false, nil
	}
	update(job)
	return true, nil
}

func (s *Store) SetJobExec(_ context.Context, envID, id, execID string) (bool, error) {
	return s.updateJob(envID, id, func(j *domain.Job) { j.ExecID = execID })
}

func (s *Store) RequestJobCancel(_ context.Context, envID, id string, at time.Time) (bool, error) {
	return s.updateJob(envID, id, func(j *domain.Job) {
		if j.CancelRequestedAt == nil {
			j.CancelRequestedAt = &at
		}
	})
}

func (s *Store) FinishJob(_ context.Context, envID, id string, result domain.JobResult) (bool, error) {
	return s.updateJob(envID, id, func(j *domain.Job) { j.JobResult = result })
}

func (s *Store) DeleteJobs(_ context.Context, envID string, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(s.jobs[envID], id)
	}
	return nil
}
