package engine

import (
	"context"

	"haas/internal/job"
	"haas/internal/platform/telemetry"
)

func (e Traced) CreateJob(ctx context.Context, id string, spec job.Spec) (execID string, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.create")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.CreateJob(ctx, id, spec)
}
func (e Traced) StartJob(ctx context.Context, execID string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.start")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.StartJob(ctx, execID)
}
func (e Traced) InspectJob(ctx context.Context, id, jobID, execID string) (o job.Observation, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.inspect")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.InspectJob(ctx, id, jobID, execID)
}
func (e Traced) CancelJob(ctx context.Context, id, jobID string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.cancel")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.CancelJob(ctx, id, jobID)
}
func (e Traced) ReadJobLog(ctx context.Context, id, jobID, stream string, offset int64, limit int) (c job.LogChunk, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.logs")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.ReadJobLog(ctx, id, jobID, stream, offset, limit)
}

// MockJobs is the background job part of MockEngine.
type MockJobs struct {
	CreateJobFn  func(ctx context.Context, containerID string, spec job.Spec) (string, error)
	StartJobFn   func(ctx context.Context, execID string) error
	InspectJobFn func(ctx context.Context, containerID, jobID, execID string) (job.Observation, error)
	CancelJobFn  func(ctx context.Context, containerID, jobID string) error
	ReadJobLogFn func(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (job.LogChunk, error)
}

func (m *MockJobs) CreateJob(ctx context.Context, containerID string, spec job.Spec) (string, error) {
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

func (m *MockJobs) InspectJob(ctx context.Context, containerID, jobID, execID string) (job.Observation, error) {
	if m.InspectJobFn != nil {
		return m.InspectJobFn(ctx, containerID, jobID, execID)
	}
	return job.Observation{Result: job.Result{State: job.Running}}, nil
}

func (m *MockJobs) CancelJob(ctx context.Context, containerID, jobID string) error {
	if m.CancelJobFn != nil {
		return m.CancelJobFn(ctx, containerID, jobID)
	}
	return nil
}

func (m *MockJobs) ReadJobLog(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (job.LogChunk, error) {
	if m.ReadJobLogFn != nil {
		return m.ReadJobLogFn(ctx, containerID, jobID, stream, offset, limit)
	}
	return job.LogChunk{Offset: offset}, nil
}
