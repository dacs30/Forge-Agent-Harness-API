package engine

import (
	"context"
	"io"

	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/file"
	"haas/internal/job"
	"haas/internal/snapshot"
)

// Engine is everything the container runtime does.
type Engine interface {
	// CreateContainer provisions and starts a container per the environment spec.
	// Returns the Docker container ID.
	CreateContainer(ctx context.Context, env *environment.Environment) (containerID string, err error)

	// StartContainer starts a created container.
	StartContainer(ctx context.Context, containerID string) error

	// StopContainer stops and removes a container and its volumes.
	StopContainer(ctx context.Context, containerID string) error

	execution.Runtime
	file.Runtime

	// ExtractArchive extracts an uncompressed tar stream into destDir inside the
	// container, creating destDir if it does not exist. Used to install
	// multi-file skill directories.
	ExtractArchive(ctx context.Context, containerID, destDir string, tarStream io.Reader) error

	snapshot.Runtime

	job.Runtime
}

// ContainerInfo is a container as found at startup. Owned means that this
// deployment created it.
type ContainerInfo struct {
	ID, EnvID, State string
	Owned            bool
}
