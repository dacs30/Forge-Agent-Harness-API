package job

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("job not found")

// Repository stores background jobs. Callers must first authorize access to the
// environment: these methods are scoped to it, not to a user. Jobs are deleted
// with their environment. Once a job is terminal its record never changes.
type Repository interface {
	// CreateJob returns environment.ErrNotFound unless the environment exists and is running.
	CreateJob(ctx context.Context, job *Job) error
	GetJob(ctx context.Context, envID, id string) (*Job, error)
	// ListJobs returns the newest jobs first.
	ListJobs(ctx context.Context, envID string) ([]*Job, error)
	// SetJobExec, RequestJobCancel and FinishJob report whether an unfinished job was updated.
	SetJobExec(ctx context.Context, envID, id, execID string) (bool, error)
	// RequestJobCancel keeps the time of the first request.
	RequestJobCancel(ctx context.Context, envID, id string, at time.Time) (bool, error)
	FinishJob(ctx context.Context, envID, id string, result Result) (bool, error)
	DeleteJobs(ctx context.Context, envID string, ids []string) error
}

// ErrNotStarted means that the runtime rejected a start, so nothing runs.
// Any other StartJob error leaves the outcome open: use InspectJob.
var ErrNotStarted = errors.New("job was not started")

// Observation is the state of a job as seen now.
type Observation struct {
	Result
	// Unstarted means that StartJob has not taken effect, at least not yet.
	Unstarted bool
}

// Runtime runs supervised background commands.
type Runtime interface {
	// CreateJob prepares a job without running it. Persist the returned exec ID
	// before calling StartJob, so that a job that runs can always be found.
	CreateJob(ctx context.Context, containerID string, spec Spec) (execID string, err error)
	StartJob(ctx context.Context, execID string) error
	// InspectJob returns an error, never a guess, if the runtime is unavailable.
	InspectJob(ctx context.Context, containerID, jobID, execID string) (Observation, error)
	// CancelJob asks the supervisor to stop the job. It is idempotent.
	CancelJob(ctx context.Context, containerID, jobID string) error
	// ReadJobLog returns up to limit bytes at or after offset.
	ReadJobLog(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (LogChunk, error)
}
