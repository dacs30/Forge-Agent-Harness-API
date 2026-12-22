package engine

import (
	"context"
	"io"

	"haas/internal/domain"
	"haas/internal/environment"
	"haas/internal/platform/telemetry"
)

// Traced instruments the lifecycle and execution boundary, not Docker HTTP payloads.
type Traced struct{ Engine }

func (e Traced) CreateContainer(ctx context.Context, env *environment.Environment) (id string, err error) {
	ctx, span := telemetry.Start(ctx, "engine.create")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.CreateContainer(ctx, env)
}
func (e Traced) StartContainer(ctx context.Context, id string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.start")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.StartContainer(ctx, id)
}
func (e Traced) StopContainer(ctx context.Context, id string) (err error) {
	ctx, span := telemetry.Start(ctx, "engine.stop")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.StopContainer(ctx, id)
}
func (e Traced) Exec(ctx context.Context, id string, req domain.ExecRequest) (r io.ReadCloser, err error) {
	ctx, span := telemetry.Start(ctx, "engine.exec")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.Exec(ctx, id, req)
}
func (e Traced) ExecInteractive(ctx context.Context, id string, req domain.ExecRequest) (s InteractiveSession, err error) {
	ctx, span := telemetry.Start(ctx, "engine.interactive")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.ExecInteractive(ctx, id, req)
}
func (e Traced) ExecExitCode(ctx context.Context, id string) (code int, err error) {
	ctx, span := telemetry.Start(ctx, "engine.exit")
	defer func() { telemetry.End(span, err) }()
	return e.Engine.ExecExitCode(ctx, id)
}
