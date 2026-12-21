package domain

import "time"

type JobState string

const (
	JobStarting  JobState = "starting"
	JobRunning   JobState = "running"
	JobExited    JobState = "exited"
	JobCancelled JobState = "cancelled"
	JobTimedOut  JobState = "timed_out"
	JobFailed    JobState = "failed" // the command never ran
	JobLost      JobState = "lost"   // the outcome cannot be known
)

// Terminal states never change once stored.
func (s JobState) Terminal() bool {
	switch s {
	case JobExited, JobCancelled, JobTimedOut, JobFailed, JobLost:
		return true
	}
	return false
}

// Job is a command that runs in an environment independently of a request.
type Job struct {
	ID                string     `json:"id"`
	EnvironmentID     string     `json:"environment_id"`
	Command           []string   `json:"command"`
	WorkingDir        string     `json:"working_dir,omitempty"`
	TimeoutSeconds    int        `json:"timeout_seconds,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	CancelRequestedAt *time.Time `json:"cancel_requested_at,omitempty"`
	ExecID            string     `json:"-"`
	JobResult
}

// JobResult is the observed part of a job.
type JobResult struct {
	State       JobState   `json:"state"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	Signal      int        `json:"signal,omitempty"`
	Error       string     `json:"error,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	StdoutBytes int64      `json:"stdout_bytes"`
	StderrBytes int64      `json:"stderr_bytes"`
}

// JobSpec is what the engine needs to run a job.
type JobSpec struct {
	ID          string
	Command     []string
	WorkingDir  string
	Timeout     time.Duration // 0 = none
	CancelGrace time.Duration
	LogMaxBytes int64    // per stream
	Prune       []string // finished jobs whose files should be removed
}

type JobStartRequest struct {
	Command        []string `json:"command"`
	WorkingDir     string   `json:"working_dir"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}

// JobLogChunk is a contiguous range of one output stream.
type JobLogChunk struct {
	Offset  int64 // absolute position of Data, after skipping discarded output
	Data    []byte
	End     int64 // stream length as last recorded by the supervisor
	Dropped int64 // bytes that could not be stored
}

type JobLogs struct {
	Stream       string `json:"stream"`
	Encoding     string `json:"encoding"` // "utf-8" or "base64"
	Data         string `json:"data"`
	Offset       int64  `json:"offset"`
	NextOffset   int64  `json:"next_offset"`
	SkippedBytes int64  `json:"skipped_bytes"`
	DroppedBytes int64  `json:"dropped_bytes"`
	EOF          bool   `json:"eof"`
}
