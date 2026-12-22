package execution

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"haas/internal/environment"
	"haas/internal/platform/telemetry"
)

// A terminal counts as use while it is open. This must be shorter than any
// sensible idle timeout.
const terminalKeepAlive = 30 * time.Second

// Client is the user's side of a terminal.
type Client interface {
	// Receive blocks until the next input. An error ends the terminal.
	Receive() (Input, error)
	Write(output []byte) error
	// Exited is called last, with -1 if the exit code could not be read.
	Exited(code int) error
	// Close disconnects the client and unblocks Receive.
	Close() error
}

// Input is typed data, or a new terminal size if Cols and Rows are set.
type Input struct {
	Data       []byte
	Cols, Rows uint
}

// RunTerminal connects client to a command on a terminal in env, by default
// bash, until either side ends. It returns ErrStart if the command did not
// start; otherwise it closes client.
func (s *Service) RunTerminal(ctx context.Context, env *environment.Environment, req Request, client Client) error {
	if len(req.Command) == 0 {
		req.Command = []string{"bash"}
	}
	spanCtx, span := telemetry.Start(ctx, "service.interactive")
	defer span.End()
	code, failed := 0, true
	defer func() { telemetry.Execution(spanCtx, code, true, failed) }()
	ctx, cancel := context.WithCancel(spanCtx)
	defer cancel()

	terminal, err := s.runtime.ExecInteractive(ctx, env.ContainerID, req)
	if err != nil {
		s.logger.Error("exec interactive failed", "env_id", env.ID) // the cause can contain the command
		return ErrStart
	}
	s.logger.Info("terminal opened", "env_id", env.ID)

	// Each direction blocks on a read that only closing its source interrupts.
	// So whichever ends first closes both, or the other would never return.
	closeBoth := sync.OnceFunc(func() {
		cancel()
		terminal.Close()
		client.Close()
	})
	defer closeBoth()

	s.envs.Touch(ctx, env)
	go s.keepAlive(ctx, env)

	var wg sync.WaitGroup
	wg.Go(func() {
		defer closeBoth()
		code, failed = s.forwardOutput(ctx, env, terminal, client)
	})
	wg.Go(func() {
		defer closeBoth()
		s.forwardInput(ctx, env, terminal, client)
	})
	wg.Wait()
	s.logger.Info("terminal closed", "env_id", env.ID)
	return nil
}

func (s *Service) keepAlive(ctx context.Context, env *environment.Environment) {
	ticker := time.NewTicker(terminalKeepAlive)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.envs.Touch(ctx, env)
		}
	}
}

func (s *Service) forwardOutput(ctx context.Context, env *environment.Environment, terminal Terminal, client Client) (code int, failed bool) {
	buf := make([]byte, 32*1024)
	for {
		n, err := terminal.Reader().Read(buf)
		if n > 0 && client.Write(buf[:n]) != nil {
			return 0, true
		}
		if err != nil {
			failed = !errors.Is(err, io.EOF) || ctx.Err() != nil
			break
		}
	}
	// ctx is already cancelled if the client disconnected.
	exitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	code, err := s.runtime.ExecExitCode(exitCtx, terminal.ExecID())
	if err != nil {
		s.logger.Error("failed to get exit code", "env_id", env.ID)
		code = -1
	}
	if client.Exited(code) != nil {
		failed = true
	}
	return code, failed
}

func (s *Service) forwardInput(ctx context.Context, env *environment.Environment, terminal Terminal, client Client) {
	for {
		in, err := client.Receive()
		if err != nil {
			return
		}
		if in.Cols > 0 && in.Rows > 0 {
			if err := terminal.Resize(ctx, in.Cols, in.Rows); err != nil {
				s.logger.Warn("resize failed", "error", err, "env_id", env.ID)
			}
		}
		if len(in.Data) > 0 {
			if _, err := terminal.Write(in.Data); err != nil {
				return
			}
		}
	}
}
