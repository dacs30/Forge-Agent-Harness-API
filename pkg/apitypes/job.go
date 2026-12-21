package apitypes

import "time"

// Job states. All but starting and running are final.
const (
	JobStarting  = "starting"
	JobRunning   = "running"
	JobExited    = "exited"    // the command ended; see ExitCode
	JobCancelled = "cancelled" // cancelled before the command ended
	JobTimedOut  = "timed_out"
	JobFailed    = "failed" // the command never ran; see Error
	JobLost      = "lost"   // the outcome is unknown; see Error
)

type StartJobRequest struct {
	Command        []string `json:"command"`
	WorkingDir     string   `json:"working_dir,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"` // 0 = no limit
}

// Job is a background command in an environment.
type Job struct {
	ID                string     `json:"id"`
	EnvironmentID     string     `json:"environment_id"`
	Command           []string   `json:"command"`
	WorkingDir        string     `json:"working_dir,omitempty"`
	TimeoutSeconds    int        `json:"timeout_seconds,omitempty"`
	State             string     `json:"state"`
	ExitCode          *int       `json:"exit_code,omitempty"`
	Signal            int        `json:"signal,omitempty"`
	Error             string     `json:"error,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	CancelRequestedAt *time.Time `json:"cancel_requested_at,omitempty"`
	StdoutBytes       int64      `json:"stdout_bytes"`
	StderrBytes       int64      `json:"stderr_bytes"`
}

// Finished reports whether the state is final.
func (j *Job) Finished() bool {
	return j.State != JobStarting && j.State != JobRunning
}

// JobLogsOptions selects a range of one stream. Zero values mean stdout, from
// the start, with the server's default limit.
type JobLogsOptions struct {
	Stream string // "stdout" or "stderr"
	Offset int64
	Limit  int
}

// JobLogs is part of a stream. Pass NextOffset as Offset to continue until EOF.
type JobLogs struct {
	Stream       string `json:"stream"`
	Encoding     string `json:"encoding"` // "utf-8" or "base64"
	Data         string `json:"data"`
	Offset       int64  `json:"offset"`
	NextOffset   int64  `json:"next_offset"`
	SkippedBytes int64  `json:"skipped_bytes"` // discarded by rotation before Offset
	DroppedBytes int64  `json:"dropped_bytes"` // never stored, e.g. disk full
	EOF          bool   `json:"eof"`
}
