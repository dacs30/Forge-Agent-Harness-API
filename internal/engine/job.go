package engine

import (
	"context"
	"errors"

	"haas/internal/domain"
	"haas/internal/platform/telemetry"
)

// ErrJobNotStarted means that the runtime rejected a start, so nothing runs.
// Any other StartJob error leaves the outcome open: use InspectJob.
var ErrJobNotStarted = errors.New("job was not started")

// JobObservation is the state of a job as seen now.
type JobObservation struct {
	domain.JobResult
	// Unstarted means that StartJob has not taken effect, at least not yet.
	Unstarted bool
}

// JobEngine runs supervised background commands. See docs/jobs.md.
type JobEngine interface {
	// CreateJob prepares a job without running it. Persist the returned exec ID
	// before calling StartJob, so that a job that runs can always be found.
	CreateJob(ctx context.Context, containerID string, spec domain.JobSpec) (execID string, err error)
	StartJob(ctx context.Context, execID string) error
	// InspectJob returns an error, never a guess, if the runtime is unavailable.
	InspectJob(ctx context.Context, containerID, jobID, execID string) (JobObservation, error)
	// CancelJob asks the supervisor to stop the job. It is idempotent.
	CancelJob(ctx context.Context, containerID, jobID string) error
	// ReadJobLog returns up to limit bytes at or after offset.
	ReadJobLog(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (domain.JobLogChunk, error)
}

func (e Traced) CreateJob(ctx context.Context, id string, spec domain.JobSpec) (execID string, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.create")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.CreateJob(ctx, id, spec)
}
func (e Traced) StartJob(ctx context.Context, execID string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.start")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.StartJob(ctx, execID)
}
func (e Traced) InspectJob(ctx context.Context, id, jobID, execID string) (o JobObservation, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.inspect")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.InspectJob(ctx, id, jobID, execID)
}
func (e Traced) CancelJob(ctx context.Context, id, jobID string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.cancel")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.CancelJob(ctx, id, jobID)
}
func (e Traced) ReadJobLog(ctx context.Context, id, jobID, stream string, offset int64, limit int) (c domain.JobLogChunk, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.logs")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.ReadJobLog(ctx, id, jobID, stream, offset, limit)
}

// MockJobs is the background job part of MockEngine.
type MockJobs struct {
	CreateJobFn  func(ctx context.Context, containerID string, spec domain.JobSpec) (string, error)
	StartJobFn   func(ctx context.Context, execID string) error
	InspectJobFn func(ctx context.Context, containerID, jobID, execID string) (JobObservation, error)
	CancelJobFn  func(ctx context.Context, containerID, jobID string) error
	ReadJobLogFn func(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (domain.JobLogChunk, error)
}

func (m *MockJobs) CreateJob(ctx context.Context, containerID string, spec domain.JobSpec) (string, error) {
	if m.CreateJobFn != nil {
		return m.CreateJobFn(ctx, containerID, spec)
	}
	return "exec-" + spec.ID, nil
}

func (m *MockJobs) StartJob(ctx context.Context, execID string) error {
	if m.StartJobFn != nil {
		return m.StartJobFn(ctx, execID)
	}
	return nil
}

func (m *MockJobs) InspectJob(ctx context.Context, containerID, jobID, execID string) (JobObservation, error) {
	if m.InspectJobFn != nil {
		return m.InspectJobFn(ctx, containerID, jobID, execID)
	}
	return JobObservation{JobResult: domain.JobResult{State: domain.JobRunning}}, nil
}

func (m *MockJobs) CancelJob(ctx context.Context, containerID, jobID string) error {
	if m.CancelJobFn != nil {
		return m.CancelJobFn(ctx, containerID, jobID)
	}
	return nil
}

func (m *MockJobs) ReadJobLog(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (domain.JobLogChunk, error) {
	if m.ReadJobLogFn != nil {
		return m.ReadJobLogFn(ctx, containerID, jobID, stream, offset, limit)
	}
	return domain.JobLogChunk{Offset: offset}, nil
}
