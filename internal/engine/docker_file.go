package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"

	"haas/internal/jobproto"
)

var (
	ErrFileNotFound   = errors.New("file not found")
	ErrFileNotRegular = errors.New("path is not a regular file")
	ErrFileTooLarge   = errors.New("file is larger than the read limit")
	ErrFileDenied     = errors.New("permission denied")
)

// How long the container may take to open a file, and to report a failed read.
const (
	fileOpenTimeout = 30 * time.Second
	fileExitTimeout = 5 * time.Second
)

// ReadFile streams a file through the supervisor binary, as the container's
// user. It must not use CopyFromContainer: see runSupervisor.
func (e *DockerEngine) ReadFile(ctx context.Context, containerID, path string, maxBytes int64) (io.ReadCloser, error) {
	for attempt := 0; ; attempt++ {
		file, code, err := e.openFile(ctx, containerID, path, maxBytes)
		if err != nil || file != nil {
			return file, err
		}
		// 2: installed by an older server that did not have this subcommand.
		if attempt > 0 || code != 2 && !supervisorDamaged(code) {
			return nil, fmt.Errorf("read file: the reader failed with exit code %d", code)
		}
		if err := e.installSupervisor(ctx, containerID, ""); err != nil {
			return nil, err
		}
	}
}

// openFile returns no file and an exit code if the reader did not work.
func (e *DockerEngine) openFile(ctx context.Context, containerID, path string, maxBytes int64) (io.ReadCloser, int, error) {
	created, err := e.client.ContainerExecCreate(ctx, containerID, container.ExecOptions{
		Cmd:          []string{jobproto.Supervisor, "cat", path, strconv.FormatInt(maxBytes, 10)},
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("read file exec create: %w", err)
	}
	attached, err := e.client.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return nil, 0, fmt.Errorf("read file exec attach: %w", err)
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, io.Discard, attached.Reader)
		pw.CloseWithError(err) // nil means EOF
	}()
	// Reads on the attached connection do not observe the context.
	stop := context.AfterFunc(ctx, attached.Close)
	file := &fileReader{pipe: pr, close: func() { stop(); attached.Close() }}

	opening := time.AfterFunc(fileOpenTimeout, attached.Close)
	raw := make([]byte, jobproto.FileHeaderSize)
	_, readErr := io.ReadFull(pr, raw)
	opening.Stop()
	header, err := jobproto.DecodeFileHeader(raw, maxBytes)
	if readErr != nil || err != nil {
		_ = file.Close()
		// Docker writes the reason that a command cannot start to its output.
		code, err := e.execExit(ctx, created.ID)
		return nil, code, err
	}
	if header.Error != "" {
		_ = file.Close()
		return nil, 0, fileError(header.Error)
	}
	file.left = header.Size
	return file, 0, nil
}

func (e *DockerEngine) execExit(ctx context.Context, execID string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, fileExitTimeout)
	defer cancel()
	for {
		exec, err := e.client.ContainerExecInspect(ctx, execID)
		if err != nil {
			return 0, fmt.Errorf("read file exec inspect: %w", err)
		}
		if !exec.Running {
			return exec.ExitCode, nil
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("read file: no valid response: %w", ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func fileError(reason string) error {
	switch reason {
	case jobproto.FileNotFound:
		return ErrFileNotFound
	case jobproto.FileNotRegular:
		return ErrFileNotRegular
	case jobproto.FileTooLarge:
		return ErrFileTooLarge
	case jobproto.FileDenied:
		return ErrFileDenied
	}
	return errors.New("the file could not be read")
}

// fileReader returns exactly the announced number of bytes or an error.
type fileReader struct {
	pipe  *io.PipeReader
	left  int64
	close func()
}

func (f *fileReader) Read(p []byte) (int, error) {
	if f.left == 0 {
		return 0, io.EOF
	}
	n, err := f.pipe.Read(p[:min(int64(len(p)), f.left)])
	f.left -= int64(n)
	if err == io.EOF && f.left > 0 {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (f *fileReader) Close() error {
	f.close()
	return f.pipe.Close()
}
