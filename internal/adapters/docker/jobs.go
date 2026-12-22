package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"

	"haas/internal/adapters/docker/jobproto"
	"haas/internal/adapters/docker/supervisor"
	"haas/internal/domain"
	"haas/internal/engine"
)

func (e *Engine) CreateJob(ctx context.Context, containerID string, spec domain.JobSpec) (string, error) {
	// Reinstalling every time needs no record of which containers have it, and
	// repairs a damaged copy. Running supervisors keep their own.
	if err := e.installSupervisor(ctx, containerID, spec.ID); err != nil {
		return "", err
	}
	resp, err := e.client.ContainerExecCreate(ctx, containerID, container.ExecOptions{Cmd: supervisorCommand(spec)})
	if err != nil {
		return "", fmt.Errorf("job exec create: %w", err)
	}
	return resp.ID, nil
}

// installSupervisor copies the supervisor and, if given, the job's directory.
func (e *Engine) installSupervisor(ctx context.Context, containerID, jobID string) error {
	version, err := e.client.ServerVersion(ctx)
	if err != nil {
		return fmt.Errorf("docker version: %w", err)
	}
	// The daemon's architecture is right even if the image is emulated.
	arch := version.Arch
	if version.Os != "linux" {
		arch = ""
	}
	binary, err := supervisor.Binary(arch)
	if err != nil {
		return err
	}
	install, err := installArchive(jobID, binary)
	if err != nil {
		return err
	}
	if err := e.client.CopyToContainer(ctx, containerID, "/", install, container.CopyToContainerOptions{}); err != nil {
		return fmt.Errorf("install supervisor: %w", err)
	}
	return nil
}

// supervisorCommand passes the command as separate arguments: no shell sees it.
func supervisorCommand(spec domain.JobSpec) []string {
	return append([]string{
		jobproto.Supervisor, "run",
		"-id=" + spec.ID, // first, for the supervisor's probe
		"-dir=" + spec.WorkingDir,
		"-timeout=" + spec.Timeout.String(),
		"-grace=" + spec.CancelGrace.String(),
		fmt.Sprintf("-segment=%d", spec.LogMaxBytes/jobproto.Segments),
		"-prune=" + strings.Join(spec.Prune, ","),
		"--",
	}, spec.Command...)
}

func installArchive(jobID string, binary []byte) (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	now := time.Now()
	for _, h := range []tar.Header{
		{Name: jobproto.Root, Typeflag: tar.TypeDir, Mode: 0o755},
		// World-writable, without the sticky bit, because the image may run as
		// any user and the supervisor also removes the directories of old jobs.
		{Name: jobproto.JobsDir, Typeflag: tar.TypeDir, Mode: 0o777},
		{Name: jobproto.Dir(jobID), Typeflag: tar.TypeDir, Mode: 0o777},
		{Name: jobproto.Supervisor, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(binary))},
	} {
		if jobID == "" && h.Name == jobproto.Dir("") {
			continue
		}
		h.Name, h.ModTime = strings.TrimPrefix(h.Name, "/"), now
		if err := tw.WriteHeader(&h); err != nil {
			return nil, err
		}
	}
	if _, err := tw.Write(binary); err != nil {
		return nil, err
	}
	return &buf, tw.Close()
}

func (e *Engine) StartJob(ctx context.Context, execID string) error {
	err := e.client.ContainerExecStart(ctx, execID, container.ExecStartOptions{Detach: true})
	if err == nil {
		return nil
	}
	if ctx.Err() == nil && !client.IsErrConnectionFailed(err) && isDaemonResponse(err) {
		return fmt.Errorf("%w: %w", engine.ErrJobNotStarted, err)
	}
	return fmt.Errorf("job exec start: %w", err)
}

// isDaemonResponse separates a refusal by Docker from a lost connection.
func isDaemonResponse(err error) bool {
	return errdefs.IsNotFound(err) || errdefs.IsConflict(err) || errdefs.IsInvalidArgument(err) || errdefs.IsInternal(err)
}

const (
	errSupervisorGone  = "the job supervisor stopped and no result can be read; processes it started may still be running"
	errInconsistent    = "the recorded result does not match the supervisor's exit code"
	errStatusUnwritten = "the supervisor could not record its state; the environment's disk may be full"
	errStartRejected   = "the container could not start the supervisor; it may be at its process limit"
)

func (e *Engine) InspectJob(ctx context.Context, containerID, jobID, execID string) (engine.JobObservation, error) {
	// Ask Docker first: if the supervisor has exited, its status file is final.
	exec, err := e.client.ContainerExecInspect(ctx, execID)
	known := err == nil
	if err != nil && !errdefs.IsNotFound(err) {
		return engine.JobObservation{}, fmt.Errorf("job exec inspect: %w", err)
	}
	if known && !exec.Running && exec.Pid == 0 {
		if exec.ExitCode != 0 {
			return observed(nil, domain.JobFailed, errStartRejected), nil
		}
		return engine.JobObservation{JobResult: domain.JobResult{State: domain.JobStarting}, Unstarted: true}, nil
	}
	status, err := e.readJobStatus(ctx, containerID, jobID)
	if err != nil {
		if known && exec.Running && ctx.Err() == nil {
			// Reading needs a process, which a job at the PID limit prevents.
			// Docker still vouches that the job is alive.
			return judge(true, true, 0, nil), nil
		}
		return engine.JobObservation{}, err
	}
	if !known && (status == nil || !status.State.Terminal()) {
		// Docker forgets finished execs after minutes, and all execs when it
		// restarts with live-restore. Look for the supervisor itself.
		alive, err := e.probeJob(ctx, containerID, jobID)
		if err != nil {
			return engine.JobObservation{}, err
		}
		if status, err = e.readJobStatus(ctx, containerID, jobID); err != nil {
			return engine.JobObservation{}, err
		}
		exec.Running = alive
	}
	return judge(known, exec.Running, exec.ExitCode, status), nil
}

// judge combines Docker's view of the supervisor with its untrusted status.
func judge(known, running bool, exitCode int, status *jobproto.Status) engine.JobObservation {
	switch {
	case running:
		// Even if the file says otherwise, the job is not over. If it has no
		// start time, the command has not run and may never do so.
		if status == nil || status.StartedMS == 0 {
			return observed(status, domain.JobStarting, "")
		}
		return observed(status, domain.JobRunning, "")
	case known && status == nil && exitCode == jobproto.ExitNotRun:
		return observed(nil, domain.JobFailed, errStatusUnwritten)
	case status == nil || !status.State.Terminal():
		return observed(status, domain.JobLost, errSupervisorGone)
	case known && exitCode != status.ProcessExitCode():
		return observed(status, domain.JobLost, errInconsistent)
	}
	return observed(status, status.State, "")
}

func observed(status *jobproto.Status, state domain.JobState, message string) engine.JobObservation {
	r := domain.JobResult{State: state, Error: message}
	if status == nil {
		return engine.JobObservation{JobResult: r}
	}
	r.StdoutBytes, r.StderrBytes = status.Stdout.End, status.Stderr.End
	if status.StartedMS > 0 {
		t := time.UnixMilli(status.StartedMS)
		r.StartedAt = &t
	}
	if state.Terminal() && state != domain.JobLost {
		r.ExitCode, r.Signal = status.ExitCode, status.Signal
		if status.FinishedMS > 0 {
			t := time.UnixMilli(status.FinishedMS)
			r.FinishedAt = &t
		}
		if state == domain.JobFailed {
			r.Error = failureMessage(status.Reason)
		}
	}
	return engine.JobObservation{JobResult: r}
}

func failureMessage(reason string) string {
	switch reason {
	case jobproto.ReasonNotFound:
		return "command not found, or its interpreter is missing"
	case jobproto.ReasonNotExecutable:
		return "command is not executable"
	case jobproto.ReasonWorkingDir:
		return "working_dir does not exist or is not accessible"
	case jobproto.ReasonResources:
		return "not enough processes or memory available to start the command"
	}
	return "the command could not be started"
}

// readJobStatus returns nil if the file is missing or invalid, or if the
// container no longer runs.
func (e *Engine) readJobStatus(ctx context.Context, containerID, jobID string) (*jobproto.Status, error) {
	b, code, err := e.runSupervisor(ctx, containerID, jobproto.StatusSize, "status", jobID)
	if errors.Is(err, errContainerStopped) || err == nil && code == jobproto.ExitNoStatus {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read job status: %w", err)
	}
	if code != 0 {
		return nil, fmt.Errorf("read job status: exit code %d", code)
	}
	status, err := jobproto.Decode(b)
	if err != nil {
		return nil, nil
	}
	return status, nil
}

var errContainerStopped = errors.New("container is not running")

// runSupervisor runs a short supervisor subcommand and returns at most limit
// bytes of its output. Files that a workload controls are only ever read this
// way, never with CopyFromContainer: Docker holds the container's lock until
// such a copy ends, even if the client has gone, so one huge sparse file would
// block every operation on the container.
func (e *Engine) runSupervisor(ctx context.Context, containerID string, limit int, args ...string) ([]byte, int, error) {
	for attempt := 0; ; attempt++ {
		out, exec, err := e.execBounded(ctx, containerID, limit, append([]string{jobproto.Supervisor}, args...))
		if errdefs.IsNotFound(err) || errdefs.IsConflict(err) {
			return nil, 0, e.whyNoExec(ctx, containerID, err)
		}
		if err != nil {
			return nil, 0, err
		}
		if exec.Pid != 0 && !supervisorDamaged(exec.ExitCode) {
			return out, exec.ExitCode, nil
		}
		if attempt > 0 || !supervisorDamaged(exec.ExitCode) {
			return nil, 0, errors.New("supervisor could not start; the container may be at its process limit")
		}
		if err := e.installSupervisor(ctx, containerID, ""); err != nil {
			return nil, 0, err
		}
	}
}

// supervisorDamaged recognizes Docker's exit codes for a binary that is missing
// (127), not executable (126) or not a program (255). The supervisor's own
// subcommands never return these.
func supervisorDamaged(code int) bool { return code == 126 || code == 127 || code == 255 }

func (e *Engine) whyNoExec(ctx context.Context, containerID string, cause error) error {
	info, err := e.client.ContainerInspect(ctx, containerID)
	if errdefs.IsNotFound(err) {
		return errContainerStopped
	}
	if err != nil {
		return fmt.Errorf("inspect container: %w", err)
	}
	if info.ContainerJSONBase != nil && info.State != nil && !info.State.Running {
		return errContainerStopped
	}
	return cause // for example paused by a snapshot
}

func (e *Engine) execBounded(ctx context.Context, containerID string, limit int, command []string) ([]byte, container.ExecInspect, error) {
	none := container.ExecInspect{}
	created, err := e.client.ContainerExecCreate(ctx, containerID, container.ExecOptions{Cmd: command, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return nil, none, err
	}
	attached, err := e.client.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, none, err
	}
	defer attached.Close()
	// Reads on the attached connection do not observe the context.
	defer context.AfterFunc(ctx, attached.Close)()
	out := &boundedBuffer{limit: limit}
	if _, err := stdcopy.StdCopy(out, io.Discard, attached.Reader); err != nil {
		return nil, none, errors.Join(ctx.Err(), err)
	}
	for { // the exit code can follow the end of the output
		exec, err := e.client.ContainerExecInspect(ctx, created.ID)
		if err != nil || !exec.Running {
			return out.data, exec, err
		}
		select {
		case <-ctx.Done():
			return nil, none, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

var errOutputLimit = errors.New("output exceeds its limit")

type boundedBuffer struct {
	data  []byte
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > b.limit {
		return 0, errOutputLimit
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

// probeJob reports whether the job's supervisor is alive in the container.
func (e *Engine) probeJob(ctx context.Context, containerID, jobID string) (bool, error) {
	_, code, err := e.runSupervisor(ctx, containerID, 0, "probe", jobID)
	if errors.Is(err, errContainerStopped) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("probe job: %w", err)
	}
	if code > 1 {
		return false, errors.New("probe job: inconclusive")
	}
	return code == 0, nil
}

func (e *Engine) CancelJob(ctx context.Context, containerID, jobID string) error {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	name := strings.TrimPrefix(jobproto.CancelPath(jobID), "/")
	if err := errors.Join(tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644}), tw.Close()); err != nil {
		return err
	}
	if err := e.client.CopyToContainer(ctx, containerID, "/", &buf, container.CopyToContainerOptions{}); err != nil {
		return fmt.Errorf("deliver cancel request: %w", err)
	}
	return nil
}

func (e *Engine) ReadJobLog(ctx context.Context, containerID, jobID, stream string, offset int64, limit int) (domain.JobLogChunk, error) {
	b, code, err := e.runSupervisor(ctx, containerID, jobproto.LogHeaderSize+limit,
		"logs", jobID, stream, strconv.FormatInt(offset, 10), strconv.Itoa(limit))
	if err != nil {
		return domain.JobLogChunk{}, fmt.Errorf("read job log: %w", err)
	}
	if code == jobproto.ExitNoStatus {
		return domain.JobLogChunk{Offset: offset}, nil
	}
	if code != 0 {
		return domain.JobLogChunk{}, fmt.Errorf("read job log: exit code %d", code)
	}
	return jobproto.DecodeLog(b, offset)
}
