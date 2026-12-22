package memory

import (
	"cmp"
	"context"
	"slices"
	"time"

	"haas/internal/environment"
	"haas/internal/job"
)

func copyJob(j *job.Job) *job.Job {
	c := *j
	c.Command = slices.Clone(j.Command)
	return &c
}

func (s *Store) CreateJob(_ context.Context, j *job.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if env := s.envs[j.EnvironmentID]; env == nil || env.Status != environment.StatusRunning {
		return environment.ErrNotFound
	}
	if s.jobs[j.EnvironmentID] == nil {
		s.jobs[j.EnvironmentID] = make(map[string]*job.Job)
	}
	s.jobs[j.EnvironmentID][j.ID] = copyJob(j)
	return nil
}

func (s *Store) GetJob(_ context.Context, envID, id string) (*job.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j := s.jobs[envID][id]
	if j == nil {
		return nil, job.ErrNotFound
	}
	return copyJob(j), nil
}

func (s *Store) ListJobs(_ context.Context, envID string) ([]*job.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	jobs := make([]*job.Job, 0, len(s.jobs[envID]))
	for _, j := range s.jobs[envID] {
		jobs = append(jobs, copyJob(j))
	}
	slices.SortFunc(jobs, func(a, b *job.Job) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID, a.ID))
	})
	return jobs, nil
}

func (s *Store) updateJob(envID, id string, update func(*job.Job)) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[envID][id]
	if j == nil || j.State.Terminal() {
		return false, nil
	}
	update(j)
	return true, nil
}

func (s *Store) SetJobExec(_ context.Context, envID, id, execID string) (bool, error) {
	return s.updateJob(envID, id, func(j *job.Job) { j.ExecID = execID })
}

func (s *Store) RequestJobCancel(_ context.Context, envID, id string, at time.Time) (bool, error) {
	return s.updateJob(envID, id, func(j *job.Job) {
		if j.CancelRequestedAt == nil {
			j.CancelRequestedAt = &at
		}
	})
}

func (s *Store) FinishJob(_ context.Context, envID, id string, result job.Result) (bool, error) {
	return s.updateJob(envID, id, func(j *job.Job) { j.Result = result })
}

func (s *Store) DeleteJobs(_ context.Context, envID string, ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		delete(s.jobs[envID], id)
	}
	return nil
}
