package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
)

var ErrListingTooLarge = errors.New("directory listing is too large")

const (
	listTimeout     = 30 * time.Second
	maxListOutput   = 8 << 20
	maxListedMemory = 32 << 20 // approximate, once parsed
)

// listOutput runs a listing command and reports whether it wrote any errors.
// The workload can replace the command or create any number of files, so the
// output, the memory needed to parse it and the time taken are all bounded.
func (e *DockerEngine) listOutput(ctx context.Context, containerID, path string, command ...string) (out string, failed bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	created, err := e.client.ContainerExecCreate(ctx, containerID, container.ExecOptions{Cmd: command, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return "", false, fmt.Errorf("exec create for %s: %w", command[0], err)
	}
	attached, err := e.client.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", false, fmt.Errorf("exec attach for %s: %w", command[0], err)
	}
	defer attached.Close()
	// Reads on the attached connection do not observe the context.
	defer context.AfterFunc(ctx, attached.Close)()

	stdout, stderr := &boundedBuffer{limit: maxListOutput}, &discarder{}
	if _, err := stdcopy.StdCopy(stdout, stderr, attached.Reader); err != nil {
		if errors.Is(err, errOutputLimit) {
			return "", false, ErrListingTooLarge
		}
		return "", false, fmt.Errorf("reading %s output: %w", command[0], errors.Join(ctx.Err(), err))
	}
	out = string(stdout.data)
	if !listingFits(out, path) {
		return "", false, ErrListingTooLarge
	}
	return out, stderr.written, nil
}

// listingFits estimates parsed size: every entry repeats the directory's path.
func listingFits(out, path string) bool {
	return (strings.Count(out, "\n")+1)*(len(path)+128) <= maxListedMemory
}

// discarder only remembers whether anything was written.
type discarder struct{ written bool }

func (d *discarder) Write(p []byte) (int, error) {
	d.written = d.written || len(p) > 0
	return len(p), nil
}
