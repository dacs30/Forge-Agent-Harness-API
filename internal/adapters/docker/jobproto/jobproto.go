// Package jobproto is the contract between the server and the job supervisor
// inside a container. The files are writable by the workload, so the server
// must validate everything it reads. The supervisor links this package, so it
// must not import other parts of the server. Supervisors started by an older server
// can still be running after an upgrade: only extend this format compatibly.
package jobproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

const (
	Root       = "/.haas"
	Supervisor = Root + "/supervisor"
	JobsDir    = Root + "/jobs"

	// Segments is the number of files a stream's retained log is split into.
	Segments       = 8
	MinSegmentSize = 64 << 10
	MaxSegmentSize = 1 << 30

	// StatusSize is fixed so that updates overwrite allocated space in place and
	// the final result can be recorded even when the disk is full.
	StatusSize = 1024

	// ExitNotRun is the supervisor's exit code when the command never ran.
	ExitNotRun = 125

	// ExitNoStatus is the exit code of a read when there is no valid status.
	ExitNoStatus = 3

	// LogHeaderSize is the fixed size of the JSON that precedes log data.
	LogHeaderSize = 256
)

// State is the progress of a job as its supervisor records it.
type State string

const (
	Starting  State = "starting"
	Running   State = "running"
	Exited    State = "exited"
	Cancelled State = "cancelled"
	TimedOut  State = "timed_out"
	Failed    State = "failed" // the command never ran
)

// Final reports whether the state cannot change any more.
func (s State) Final() bool {
	switch s {
	case Exited, Cancelled, TimedOut, Failed:
		return true
	}
	return false
}

// Reasons for Failed. The server maps them to text and ignores others.
const (
	ReasonNotFound      = "not_found"
	ReasonNotExecutable = "not_executable"
	ReasonWorkingDir    = "working_dir"
	ReasonResources     = "resources"
	ReasonStart         = "start"
)

func Dir(jobID string) string        { return JobsDir + "/" + jobID }
func StatusPath(jobID string) string { return Dir(jobID) + "/status" }
func CancelPath(jobID string) string { return Dir(jobID) + "/cancel" }
func SegmentPath(jobID, stream string, n int64) string {
	return Dir(jobID) + "/" + stream + "." + strconv.FormatInt(n, 10)
}

// Log describes one stream. Retained data covers [First*SegmentSize, End).
type Log struct {
	First   int64 `json:"first"`
	End     int64 `json:"end"`
	Dropped int64 `json:"dropped"`
}

type Status struct {
	State       State  `json:"state"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Signal      int    `json:"signal,omitempty"`
	Reason      string `json:"reason,omitempty"`
	StartedMS   int64  `json:"started_ms,omitempty"`
	FinishedMS  int64  `json:"finished_ms,omitempty"`
	SegmentSize int64  `json:"segment_size"`
	Stdout      Log    `json:"stdout"`
	Stderr      Log    `json:"stderr"`
}

// ProcessExitCode is the supervisor's own exit code for a final status. Docker
// reports it independently, so the server can check the status file against it.
func (s *Status) ProcessExitCode() int {
	if s.ExitCode != nil {
		return *s.ExitCode
	}
	return ExitNotRun
}

// Encode returns exactly StatusSize bytes.
func (s *Status) Encode() ([]byte, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	if len(b) > StatusSize {
		return nil, errors.New("status too large")
	}
	return append(b, bytes.Repeat([]byte{' '}, StatusSize-len(b))...), nil
}

// Decode parses and validates an untrusted status file.
func Decode(b []byte) (*Status, error) {
	if len(b) > StatusSize {
		return nil, errors.New("status too large")
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("decode status: %w", err)
	}
	if s.State != Starting && s.State != Running && !s.State.Final() {
		return nil, errors.New("invalid state")
	}
	if s.ExitCode != nil && (*s.ExitCode < 0 || *s.ExitCode > 255) || s.Signal < 0 || s.Signal > 127 {
		return nil, errors.New("invalid exit status")
	}
	if s.State == Exited && s.ExitCode == nil {
		return nil, errors.New("missing exit code")
	}
	if s.SegmentSize < MinSegmentSize || s.SegmentSize > MaxSegmentSize {
		return nil, errors.New("invalid segment size")
	}
	for _, l := range []Log{s.Stdout, s.Stderr} {
		if l.First < 0 || l.End < 0 || l.Dropped < 0 || l.First > l.End/s.SegmentSize || l.End/s.SegmentSize-l.First > Segments {
			return nil, errors.New("invalid log position")
		}
	}
	return &s, nil
}

type logHeader struct {
	Offset  int64 `json:"offset"`
	End     int64 `json:"end"`
	Dropped int64 `json:"dropped"`
}

// LogChunk is a contiguous range of one output stream.
type LogChunk struct {
	Offset  int64 // absolute position of Data, after skipping discarded output
	Data    []byte
	End     int64 // stream length as last recorded by the supervisor
	Dropped int64 // bytes that could not be stored
}

func EncodeLog(c LogChunk) ([]byte, error) {
	b, err := json.Marshal(logHeader{c.Offset, c.End, c.Dropped})
	if err != nil {
		return nil, err
	}
	b = append(b, bytes.Repeat([]byte{' '}, LogHeaderSize-len(b))...)
	return append(b, c.Data...), nil
}

// DecodeLog parses untrusted output for a read that started at offset.
func DecodeLog(b []byte, offset int64) (LogChunk, error) {
	var h logHeader
	if len(b) < LogHeaderSize {
		return LogChunk{}, errors.New("short log response")
	}
	if err := json.Unmarshal(b[:LogHeaderSize], &h); err != nil {
		return LogChunk{}, fmt.Errorf("decode log header: %w", err)
	}
	if h.Offset < offset || h.Offset > 1<<62 || h.End < 0 || h.Dropped < 0 {
		return LogChunk{}, errors.New("invalid log header")
	}
	return LogChunk{Offset: h.Offset, End: h.End, Dropped: h.Dropped, Data: b[LogHeaderSize:]}, nil
}
