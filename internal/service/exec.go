package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/store"
)

var (
	ErrCommandRequired = errors.New("command is required")
	ErrExecFailed      = errors.New("exec failed")
)

type ExecService struct {
	store  store.Store
	engine engine.Engine
	logger *slog.Logger
}

func NewExecService(s store.Store, e engine.Engine, logger *slog.Logger) *ExecService {
	if logger == nil {
		logger = slog.Default()
	}
	return &ExecService{store: s, engine: e, logger: logger}
}

type ExecTarget struct {
	env *environment.Environment
}

type ExecSession struct {
	Reader    io.ReadCloser
	envID     string
	execID    string
	hasExecID bool
}

func (s *ExecService) PrepareExec(ctx context.Context, envID, userID string) (*ExecTarget, error) {
	env, err := s.store.Get(ctx, envID, userID)
	if err != nil {
		if errors.Is(err, environment.ErrNotFound) {
			return nil, environment.ErrNotFound
		}
		return nil, fmt.Errorf("%w: %v", environment.ErrGet, err)
	}

	if env.Status != environment.StatusRunning {
		return nil, environment.ErrNotRunning
	}

	return &ExecTarget{env: env}, nil
}

func (s *ExecService) StartExec(execCtx, updateCtx context.Context, target *ExecTarget, req domain.ExecRequest) (*ExecSession, error) {
	if len(req.Command) == 0 {
		return nil, ErrCommandRequired
	}

	env := target.env

	release := s.store.BeginCommand(env.ID)
	if release == nil {
		return nil, environment.ErrNotRunning
	}
	reader, err := s.engine.Exec(execCtx, env.ContainerID, req)
	if err != nil {
		release()
		s.logger.Error("exec failed", "env_id", env.ID)
		return nil, ErrExecFailed
	}

	if err := s.store.Touch(updateCtx, env.ID, env.UserID); err != nil {
		s.logger.Error("failed to update environment last used time", "error", err, "env_id", env.ID)
	}

	// Docker's hijacked connection does not observe context cancellation.
	// Close it to unblock even a completely silent Read on disconnect.
	finish := sync.OnceValue(func() error {
		defer release()
		err := reader.Close()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(updateCtx), 5*time.Second)
		defer cancel()
		if touchErr := s.store.Touch(ctx, env.ID, env.UserID); touchErr != nil {
			s.logger.Warn("failed to record exec completion", "error", touchErr, "env_id", env.ID)
		}
		return err
	})
	stop := context.AfterFunc(execCtx, func() { _ = finish() })
	session := &ExecSession{
		Reader: &commandStream{Reader: reader, close: func() error { stop(); return finish() }},
		envID:  env.ID,
	}
	if e, ok := reader.(interface{ ExecID() string }); ok {
		session.execID = e.ExecID()
		session.hasExecID = true
	}
	return session, nil
}

type commandStream struct {
	io.Reader
	close func() error
}

func (s *commandStream) Close() error { return s.close() }

func (s *ExecService) ExitCode(ctx context.Context, session *ExecSession) (int, bool) {
	if !session.hasExecID {
		return 0, false
	}
	exitCode, err := s.engine.ExecExitCode(ctx, session.execID)
	if err != nil {
		s.logger.Error("failed to get exit code", "env_id", session.envID)
		return -1, true
	}
	return exitCode, true
}

func (s *ExecService) LogStreamError(session *ExecSession, err error) {
	s.logger.Error("stream error", "env_id", session.envID)
}
