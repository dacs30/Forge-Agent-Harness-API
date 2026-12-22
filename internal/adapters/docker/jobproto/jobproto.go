// Package jobproto is the contract between the server and the job supervisor
// inside a container. The files are writable by the workload, so the server
// must validate everything it reads. Supervisors started by an older server
// can still be running after an upgrade: only extend this format compatibly.
package jobproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"haas/internal/domain"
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

// Reasons for JobFailed. The server maps them to text and ignores others.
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
	State       domain.JobState `json:"state"`
	ExitCode    *int            `json:"exit_code,omitempty"`
	Signal      int             `json:"signal,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	StartedMS   int64           `json:"started_ms,omitempty"`
	FinishedMS  int64           `json:"finished_ms,omitempty"`
	SegmentSize int64           `json:"segment_size"`
	Stdout      Log             `json:"stdout"`
	Stderr      Log             `json:"stderr"`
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
	if s.State != domain.JobStarting && s.State != domain.JobRunning && (!s.State.Terminal() || s.State == domain.JobLost) {
		return nil, errors.New("invalid state")
	}
	if s.ExitCode != nil && (*s.ExitCode < 0 || *s.ExitCode > 255) || s.Signal < 0 || s.Signal > 127 {
		return nil, errors.New("invalid exit status")
	}
	if s.State == domain.JobExited && s.ExitCode == nil {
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

func EncodeLog(c domain.JobLogChunk) ([]byte, error) {
	b, err := json.Marshal(logHeader{c.Offset, c.End, c.Dropped})
	if err != nil {
		return nil, err
	}
	b = append(b, bytes.Repeat([]byte{' '}, LogHeaderSize-len(b))...)
	return append(b, c.Data...), nil
}

// DecodeLog parses untrusted output for a read that started at offset.
func DecodeLog(b []byte, offset int64) (domain.JobLogChunk, error) {
	var h logHeader
	if len(b) < LogHeaderSize {
		return domain.JobLogChunk{}, errors.New("short log response")
	}
	if err := json.Unmarshal(b[:LogHeaderSize], &h); err != nil {
		return domain.JobLogChunk{}, fmt.Errorf("decode log header: %w", err)
	}
	if h.Offset < offset || h.Offset > 1<<62 || h.End < 0 || h.Dropped < 0 {
		return domain.JobLogChunk{}, errors.New("invalid log header")
	}
	return domain.JobLogChunk{Offset: h.Offset, End: h.End, Dropped: h.Dropped, Data: b[LogHeaderSize:]}, nil
}
