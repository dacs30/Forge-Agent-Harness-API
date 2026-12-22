package store

import (
	"context"
	"errors"
	"time"

	"haas/internal/domain"
)

var ErrJobNotFound = errors.New("job not found")

// JobStore persists background jobs. Callers must first authorize access to the
// environment: these methods are scoped to it, not to a user. Jobs are deleted
// with their environment. Once a job is terminal its record never changes.
type JobStore interface {
	// CreateJob returns ErrNotFound unless the environment exists and is running.
	CreateJob(ctx context.Context, job *domain.Job) error
	GetJob(ctx context.Context, envID, id string) (*domain.Job, error)
	// ListJobs returns the newest jobs first.
	ListJobs(ctx context.Context, envID string) ([]*domain.Job, error)
	// SetJobExec, RequestJobCancel and FinishJob report whether an unfinished job was updated.
	SetJobExec(ctx context.Context, envID, id, execID string) (bool, error)
	// RequestJobCancel keeps the time of the first request.
	RequestJobCancel(ctx context.Context, envID, id string, at time.Time) (bool, error)
	FinishJob(ctx context.Context, envID, id string, result domain.JobResult) (bool, error)
	DeleteJobs(ctx context.Context, envID string, ids []string) error
}
