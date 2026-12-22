// Package execution runs commands in environments while a client is attached:
// one-off commands and interactive terminals. Package job runs commands that
// outlive their client.
package execution

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"haas/internal/environment"
)

var (
	ErrCommandRequired = errors.New("command is required")
	// ErrStart hides the cause, which can contain the command.
	ErrStart = errors.New("exec failed")
)

type Request struct {
	Command        []string `json:"command"`
	WorkingDir     string   `json:"working_dir"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	CaptureOutput  bool     `json:"capture_output"`
}

// Runtime starts commands in containers.
type Runtime interface {
	Exec(ctx context.Context, containerID string, req Request) (Process, error)
	// ExecInteractive starts a command on a terminal, with stdin attached.
	ExecInteractive(ctx context.Context, containerID string, req Request) (Terminal, error)
	// ExecExitCode returns the exit code of a completed command.
	ExecExitCode(ctx context.Context, execID string) (int, error)
}

// Process is a started command.
type Process interface {
	// Output passes output to handler as it arrives, until the command ends,
	// handler fails or the process is closed. stream is "stdout" or "stderr".
	Output(handler func(stream string, data []byte) error) error
	// ExecID identifies the command for ExecExitCode. It is empty if unknown.
	ExecID() string
	// Close detaches from the command and unblocks Output.
	Close() error
}

// Terminal is a started command on a terminal. Write sends input.
type Terminal interface {
	io.Writer
	Reader() io.Reader // output; stdout and stderr are merged
	Resize(ctx context.Context, cols, rows uint) error
	Close() error // also unblocks Reader
	ExecID() string
}

type Service struct {
	envs    *environment.Service
	runtime Runtime
	logger  *slog.Logger
}

func NewService(envs *environment.Service, runtime Runtime, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{envs: envs, runtime: runtime, logger: logger}
}
