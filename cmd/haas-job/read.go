package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"syscall"
	"time"

	"haas/internal/adapters/docker/jobproto"
	"haas/internal/domain"
)

// read serves the server's status and log reads. It runs in the container so
// that what it reads is bounded here, whatever the workload did to the files.
func read(args []string, out io.Writer) int {
	if len(args) == 2 && args[0] == "status" {
		status, err := readStatus(args[1])
		if err != nil {
			return jobproto.ExitNoStatus
		}
		b, err := status.Encode()
		if err != nil {
			return jobproto.ExitNoStatus
		}
		return write(out, b)
	}
	if len(args) != 5 || args[0] != "logs" {
		return 2
	}
	id, stream := args[1], args[2]
	offset, err1 := strconv.ParseInt(args[3], 10, 64)
	limit, err2 := strconv.Atoi(args[4])
	if err1 != nil || err2 != nil || offset < 0 || limit < 1 {
		return 2
	}
	chunk, err := readLog(
		func() (*jobproto.Status, error) { return readStatus(id) },
		func(segment, at int64, n int) ([]byte, bool, error) {
			b, err := readRegular(jobproto.SegmentPath(id, stream, segment), at, n)
			return b, err == nil, nil
		}, stream, offset, limit)
	if err != nil {
		return jobproto.ExitNoStatus
	}
	b, err := jobproto.EncodeLog(chunk)
	if err != nil {
		return 2
	}
	return write(out, b)
}

func write(out io.Writer, b []byte) int {
	if _, err := out.Write(b); err != nil {
		return 2
	}
	return 0
}

func readStatus(id string) (*jobproto.Status, error) {
	for attempt := 0; ; attempt++ {
		b, err := readRegular(jobproto.StatusPath(id), 0, jobproto.StatusSize)
		if err != nil {
			return nil, err
		}
		status, err := jobproto.Decode(b)
		if err == nil || attempt == 2 {
			return status, err
		}
		time.Sleep(10 * time.Millisecond) // may have been read during an update
	}
}

// readRegular reads up to n bytes without following links or blocking on a FIFO.
func readRegular(path string, at int64, n int) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fs.ErrInvalid
	}
	b := make([]byte, n)
	got, err := f.ReadAt(b, at)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b[:got], nil
}

// readLog collects a contiguous range, starting at the oldest retained byte if
// the requested one was discarded.
func readLog(
	readStatus func() (*jobproto.Status, error),
	readSegment func(segment, at int64, n int) ([]byte, bool, error),
	stream string, offset int64, limit int,
) (domain.JobLogChunk, error) {
	for attempt := 0; ; attempt++ {
		status, err := readStatus()
		if err != nil {
			return domain.JobLogChunk{}, err
		}
		pos := status.Stdout
		if stream == "stderr" {
			pos = status.Stderr
		}
		size, next := status.SegmentSize, max(offset, pos.First*status.SegmentSize)
		chunk := domain.JobLogChunk{Offset: next, End: pos.End, Dropped: pos.Dropped}
		rotated := false
		for len(chunk.Data) < limit {
			segment := next / size
			b, found, err := readSegment(segment, next%size, int(min(int64(limit-len(chunk.Data)), size-next%size)))
			if err != nil {
				return domain.JobLogChunk{}, err
			}
			chunk.Data = append(chunk.Data, b...)
			next += int64(len(b))
			segmentEnd := (segment + 1) * size
			if next == segmentEnd {
				continue
			}
			if len(chunk.Data) > 0 || pos.End < segmentEnd {
				break // enough, or the live end of the stream
			}
			// The segment was complete but is gone. Usually it was rotated away
			// since the status was read; otherwise someone deleted it, so skip it.
			if !found && attempt < 3 {
				rotated = true
				break
			}
			next = segmentEnd
			chunk.Offset = next
		}
		if !rotated {
			chunk.End = max(chunk.End, next)
			return chunk, nil
		}
	}
}
