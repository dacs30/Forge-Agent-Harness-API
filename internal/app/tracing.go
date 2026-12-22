package app

import (
	"context"

	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/job"
	"haas/internal/platform/telemetry"
)

// traced instruments the lifecycle and execution boundary, not Docker HTTP payloads.
type traced struct{ Runtime }

func (t traced) CreateContainer(ctx context.Context, env *environment.Environment) (id string, err error) {
	ctx, span := telemetry.Start(ctx, "engine.create")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.CreateContainer(ctx, env)
}
func (t traced) StartContainer(ctx context.Context, id string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.start")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.StartContainer(ctx, id)
}
func (t traced) StopContainer(ctx context.Context, id string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.stop")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.StopContainer(ctx, id)
}
func (t traced) Exec(ctx context.Context, id string, req execution.Request) (p execution.Process, err error) {
	ctx, span := telemetry.Start(ctx, "engine.exec")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.Exec(ctx, id, req)
}
func (t traced) ExecInteractive(ctx context.Context, id string, req execution.Request) (terminal execution.Terminal, err error) {
	ctx, span := telemetry.Start(ctx, "engine.interactive")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.ExecInteractive(ctx, id, req)
}
func (t traced) ExecExitCode(ctx context.Context, id string) (code int, err error) {
	ctx, span := telemetry.Start(ctx, "engine.exit")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.ExecExitCode(ctx, id)
}

func (t traced) CreateJob(ctx context.Context, id string, spec job.Spec) (execID string, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.create")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.CreateJob(ctx, id, spec)
}
func (t traced) StartJob(ctx context.Context, execID string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.start")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.StartJob(ctx, execID)
}
func (t traced) InspectJob(ctx context.Context, id, jobID, execID string) (o job.Observation, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.inspect")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.InspectJob(ctx, id, jobID, execID)
}
func (t traced) CancelJob(ctx context.Context, id, jobID string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.cancel")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.CancelJob(ctx, id, jobID)
}
func (t traced) ReadJobLog(ctx context.Context, id, jobID, stream string, offset int64, limit int) (c job.LogChunk, err error) {
	ctx, span := telemetry.Start(ctx, "engine.job.logs")
	defer func() { telemetry.End(span, err) }()
	return t.Runtime.ReadJobLog(ctx, id, jobID, stream, offset, limit)
}
