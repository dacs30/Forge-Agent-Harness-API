package engine

import (
	"context"
	"io"

	"haas/internal/domain"
	"haas/internal/environment"
	"haas/internal/file"
	"haas/internal/snapshot"
)

// InteractiveSession is a live, bidirectional TTY exec session on a container.
// Write sends bytes to stdin; Reader returns the merged stdout/stderr TTY stream.
type InteractiveSession interface {
	io.Writer                                          // stdin
	Reader() io.Reader                                 // merged stdout/stderr (raw TTY)
	Resize(ctx context.Context, cols, rows uint) error // resize the terminal
	Close() error                                      // close the connection
	ExecID() string                                    // Docker exec ID (for exit code)
}

type Engine interface {
	// CreateContainer provisions and starts a container per the environment spec.
	// Returns the Docker container ID.
	CreateContainer(ctx context.Context, env *environment.Environment) (containerID string, err error)

	// StartContainer starts a created container.
	StartContainer(ctx context.Context, containerID string) error

	// StopContainer stops and removes a container and its volumes.
	StopContainer(ctx context.Context, containerID string) error

	// Exec runs a command inside a running container.
	// Returns a reader for the multiplexed stdout/stderr stream.
	Exec(ctx context.Context, containerID string, req domain.ExecRequest) (io.ReadCloser, error)

	// ExecInteractive opens a TTY exec session with stdin attached.
	// Used for WebSocket-based interactive terminals.
	ExecInteractive(ctx context.Context, containerID string, req domain.ExecRequest) (InteractiveSession, error)

	// ExecExitCode returns the exit code of a completed exec.
	ExecExitCode(ctx context.Context, execID string) (int, error)

	file.Runtime

	// ExtractArchive extracts an uncompressed tar stream into destDir inside the
	// container, creating destDir if it does not exist. Used to install
	// multi-file skill directories.
	ExtractArchive(ctx context.Context, containerID, destDir string, tarStream io.Reader) error

	snapshot.Runtime

	JobEngine
}

// ContainerInfo is a container as found at startup. Owned means that this
// deployment created it.
type ContainerInfo struct {
	ID, EnvID, State string
	Owned            bool
}
