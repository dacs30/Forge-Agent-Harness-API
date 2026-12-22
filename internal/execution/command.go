package execution

import (
	"context"
	"sync"
	"time"

	"haas/internal/environment"
	"haas/internal/platform/telemetry"
)

// Output receives what a command produces. If a method returns an error, the
// client is assumed to be gone.
type Output interface {
	// Started is called once, before any output.
	Started()
	Write(stream string, data []byte) error
	// Exited is called last, unless the exit code is unknown. The code is -1 if
	// it could not be read.
	Exited(code int) error
}

// Run runs a command in env and passes its output to out until it ends, times
// out or ctx is cancelled. It returns an error only if the command did not
// start, in which case out has not been used.
func (s *Service) Run(ctx context.Context, env *environment.Environment, req Request, out Output) error {
	// Uses of the environment are recorded even after the command times out.
	clientCtx := ctx
	if req.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	ctx, span := telemetry.Start(ctx, "service.exec")
	defer span.End()
	if len(req.Command) == 0 {
		return ErrCommandRequired
	}
	var code int
	var known bool
	failed := true
	defer func() { telemetry.Execution(ctx, code, known, failed) }()

	process, closeProcess, err := s.start(ctx, clientCtx, env, req)
	if err != nil {
		return err
	}
	defer closeProcess()

	out.Started()
	err = process.Output(out.Write)
	if err != nil {
		s.logger.Error("stream error", "env_id", env.ID) // the cause can contain output
	}
	failed = err != nil
	if process.ExecID() == "" {
		return nil
	}
	known = true
	if code, err = s.runtime.ExecExitCode(ctx, process.ExecID()); err != nil {
		s.logger.Error("failed to get exit code", "env_id", env.ID)
		code = -1
	}
	if err := out.Exited(code); err != nil {
		failed = true
	}
	return nil
}

// start starts a command and keeps env in use until closeProcess is called or
// ctx ends.
func (s *Service) start(ctx, clientCtx context.Context, env *environment.Environment, req Request) (process Process, closeProcess func(), err error) {
	release, err := s.envs.Use(env)
	if err != nil {
		return nil, nil, err
	}
	process, err = s.runtime.Exec(ctx, env.ContainerID, req)
	if err != nil {
		release()
		s.logger.Error("exec failed", "env_id", env.ID) // the cause can contain the command
		return nil, nil, ErrStart
	}
	s.envs.Touch(clientCtx, env)

	finish := sync.OnceFunc(func() {
		defer release()
		process.Close()
		// The idle period starts when the command ends.
		touchCtx, cancel := context.WithTimeout(context.WithoutCancel(clientCtx), 5*time.Second)
		defer cancel()
		s.envs.Touch(touchCtx, env)
	})
	// The runtime's connection does not observe context cancellation. Close it
	// to unblock even a completely silent command on disconnect.
	stop := context.AfterFunc(ctx, finish)
	return process, func() { stop(); finish() }, nil
}
