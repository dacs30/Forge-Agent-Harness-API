package testkit

import (
	"bytes"
	"context"
	"io"

	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/file"
	"haas/internal/job"
)

// Runtime is a container runtime in which everything succeeds, unless a test
// replaces the function for it.
type Runtime struct {
	CreateContainerFn     func(ctx context.Context, env *environment.Environment) (string, error)
	StartContainerFn      func(ctx context.Context, containerID string) error
	StopContainerFn       func(ctx context.Context, containerID string) error
	ExecFn                func(ctx context.Context, containerID string, req execution.Request) (execution.Process, error)
	ExecInteractiveFn     func(ctx context.Context, containerID string, req execution.Request) (execution.Terminal, error)
	ExecExitCodeFn        func(ctx context.Context, execID string) (int, error)
	ListFilesFn           func(ctx context.Context, containerID string, path string) ([]file.Info, error)
	ReadFileFn            func(ctx context.Context, containerID string, path string) (io.ReadCloser, error)
	WriteFileFn           func(ctx context.Context, containerID string, path string, content io.Reader) error
	ExtractArchiveFn      func(ctx context.Context, containerID, destDir string, tarStream io.Reader) error
	SnapshotContainerFn   func(ctx context.Context, containerID, snapshotID string) (string, error)
	DeleteSnapshotImageFn func(ctx context.Context, imageID string) error
	Jobs

	// ExtractedArchives records destDir arguments passed to ExtractArchive, in
	// call order, for test assertions.
	ExtractedArchives []string
}

func (m *Runtime) CreateContainer(ctx context.Context, env *environment.Environment) (string, error) {
	if m.CreateContainerFn != nil {
		return m.CreateContainerFn(ctx, env)
	}
	return "mock-container-id", nil
}

func (m *Runtime) StartContainer(ctx context.Context, containerID string) error {
	if m.StartContainerFn != nil {
		return m.StartContainerFn(ctx, containerID)
	}
	return nil
}

func (m *Runtime) StopContainer(ctx context.Context, containerID string) error {
	if m.StopContainerFn != nil {
		return m.StopContainerFn(ctx, containerID)
	}
	return nil
}

func (m *Runtime) Exec(ctx context.Context, containerID string, req execution.Request) (execution.Process, error) {
	if m.ExecFn != nil {
		return m.ExecFn(ctx, containerID, req)
	}
	return &Process{}, nil
}

func (m *Runtime) ExecInteractive(ctx context.Context, containerID string, req execution.Request) (execution.Terminal, error) {
	if m.ExecInteractiveFn != nil {
		return m.ExecInteractiveFn(ctx, containerID, req)
	}
	return mockTerminal{}, nil
}

// Process is a command that writes Stdout and then ends.
type Process struct {
	Stdout io.ReadCloser // none if nil; closed by Close
	ID     string
}

func (p *Process) Output(handler func(stream string, data []byte) error) error {
	if p.Stdout == nil {
		return nil
	}
	buf := make([]byte, 1024)
	for {
		n, err := p.Stdout.Read(buf)
		if n > 0 {
			if err := handler("stdout", buf[:n]); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (p *Process) Close() error {
	if p.Stdout == nil {
		return nil
	}
	return p.Stdout.Close()
}

func (p *Process) ExecID() string { return p.ID }

// mockTerminal ends at once.
type mockTerminal struct{}

func (mockTerminal) Write(p []byte) (int, error)               { return len(p), nil }
func (mockTerminal) Reader() io.Reader                         { return &bytes.Buffer{} }
func (mockTerminal) Resize(_ context.Context, _, _ uint) error { return nil }
func (mockTerminal) Close() error                              { return nil }
func (mockTerminal) ExecID() string                            { return "mock-exec-id" }

func (m *Runtime) ExecExitCode(ctx context.Context, execID string) (int, error) {
	if m.ExecExitCodeFn != nil {
		return m.ExecExitCodeFn(ctx, execID)
	}
	return 0, nil
}

func (m *Runtime) ListFiles(ctx context.Context, containerID string, path string) ([]file.Info, error) {
	if m.ListFilesFn != nil {
		return m.ListFilesFn(ctx, containerID, path)
	}
	return nil, nil
}

func (m *Runtime) ReadFile(ctx context.Context, containerID, path string, _ int64) (io.ReadCloser, error) {
	if m.ReadFileFn != nil {
		return m.ReadFileFn(ctx, containerID, path)
	}
	return io.NopCloser(io.LimitReader(nil, 0)), nil
}

func (m *Runtime) WriteFile(ctx context.Context, containerID string, path string, content io.Reader) error {
	if m.WriteFileFn != nil {
		return m.WriteFileFn(ctx, containerID, path, content)
	}
	return nil
}

func (m *Runtime) ExtractArchive(ctx context.Context, containerID, destDir string, tarStream io.Reader) error {
	m.ExtractedArchives = append(m.ExtractedArchives, destDir)
	if m.ExtractArchiveFn != nil {
		return m.ExtractArchiveFn(ctx, containerID, destDir, tarStream)
	}
	return nil
}

func (m *Runtime) SnapshotContainer(ctx context.Context, containerID, snapshotID string) (string, error) {
	if m.SnapshotContainerFn != nil {
		return m.SnapshotContainerFn(ctx, containerID, snapshotID)
	}
	return "mock-snapshot-image-id", nil
}

func (m *Runtime) DeleteSnapshotImage(ctx context.Context, imageID string) error {
	if m.DeleteSnapshotImageFn != nil {
		return m.DeleteSnapshotImageFn(ctx, imageID)
	}
	return nil
}

// Jobs is the background job part of Runtime.
type Jobs struct {
	CreateJobFn  func(ctx context.Context, containerID string, spec job.Spec) (string, error)
	StartJobFn   func(ctx context.Context, execID string) error
	InspectJobFn func(ctx context.Context, containerID, jobID, execID string) (job.Observation, error)
	CancelJobFn  func(ctx context.Context, containerID, jobID string) error
	ReadJobLogFn func(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (job.LogChunk, error)
}

func (m *Jobs) CreateJob(ctx context.Context, containerID string, spec job.Spec) (string, error) {
	if m.CreateJobFn != nil {
		return m.CreateJobFn(ctx, containerID, spec)
	}
	return "exec-" + spec.ID, nil
}

func (m *Jobs) StartJob(ctx context.Context, execID string) error {
	if m.StartJobFn != nil {
		return m.StartJobFn(ctx, execID)
	}
	return nil
}

func (m *Jobs) InspectJob(ctx context.Context, containerID, jobID, execID string) (job.Observation, error) {
	if m.InspectJobFn != nil {
		return m.InspectJobFn(ctx, containerID, jobID, execID)
	}
	return job.Observation{Result: job.Result{State: job.Running}}, nil
}

func (m *Jobs) CancelJob(ctx context.Context, containerID, jobID string) error {
	if m.CancelJobFn != nil {
		return m.CancelJobFn(ctx, containerID, jobID)
	}
	return nil
}

func (m *Jobs) ReadJobLog(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (job.LogChunk, error) {
	if m.ReadJobLogFn != nil {
		return m.ReadJobLogFn(ctx, containerID, jobID, stream, offset, limit)
	}
	return job.LogChunk{Offset: offset}, nil
}
