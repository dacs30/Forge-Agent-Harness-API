package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"haas/pkg/apitypes"
)

func jobsPath(envID string) string {
	return "/v1/environments/" + url.PathEscape(envID) + "/jobs"
}

func jobPath(envID, jobID string) string { return jobsPath(envID) + "/" + url.PathEscape(jobID) }

func (c *Client) doJob(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.do(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return readAPIError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// StartJob runs a command in the background. It keeps running after this
// client disconnects, until it ends or its environment does.
func (c *Client) StartJob(ctx context.Context, envID string, req apitypes.StartJobRequest) (*apitypes.Job, error) {
	var out apitypes.Job
	if err := c.doJob(ctx, http.MethodPost, jobsPath(envID), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListJobs returns the jobs of an environment, newest first.
func (c *Client) ListJobs(ctx context.Context, envID string) ([]*apitypes.Job, error) {
	var out []*apitypes.Job
	if err := c.doJob(ctx, http.MethodGet, jobsPath(envID), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetJob returns the current state of a job.
func (c *Client) GetJob(ctx context.Context, envID, jobID string) (*apitypes.Job, error) {
	var out apitypes.Job
	if err := c.doJob(ctx, http.MethodGet, jobPath(envID, jobID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetJobLogs reads part of a job's stdout or stderr.
func (c *Client) GetJobLogs(ctx context.Context, envID, jobID string, opts apitypes.JobLogsOptions) (*apitypes.JobLogs, error) {
	query := url.Values{}
	if opts.Stream != "" {
		query.Set("stream", opts.Stream)
	}
	if opts.Offset != 0 {
		query.Set("offset", strconv.FormatInt(opts.Offset, 10))
	}
	if opts.Limit != 0 {
		query.Set("limit", strconv.Itoa(opts.Limit))
	}
	var out apitypes.JobLogs
	if err := c.doJob(ctx, http.MethodGet, jobPath(envID, jobID)+"/logs?"+query.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CancelJob asks a job to stop and returns without waiting for it. Poll GetJob
// until the job is finished. Cancelling a finished job has no effect.
func (c *Client) CancelJob(ctx context.Context, envID, jobID string) (*apitypes.Job, error) {
	var out apitypes.Job
	if err := c.doJob(ctx, http.MethodPost, jobPath(envID, jobID)+"/cancel", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- tools -------------------------------------------------------------------

type jobInput struct {
	EnvironmentID string `json:"environment_id"`
	JobID         string `json:"job_id"`
}

func (in jobInput) check() error {
	if err := checkID("environment_id", in.EnvironmentID); err != nil {
		return err
	}
	return checkID("job_id", in.JobID)
}

// jobResult formats a response for the model.
func jobResult[T any](v T, err error) (string, error) {
	if err != nil {
		return "", err
	}
	var text strings.Builder
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false) // keep log output readable for the model
	enc.SetIndent("", "  ")
	err = enc.Encode(v)
	return text.String(), err
}

func (c *Client) dispatchStartJob(ctx context.Context, raw json.RawMessage) (string, error) {
	var input struct {
		EnvironmentID  string `json:"environment_id"`
		Command        string `json:"command"`
		WorkingDir     string `json:"working_dir"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	if err := checkID("environment_id", input.EnvironmentID); err != nil {
		return "", err
	}
	if input.Command == "" {
		return "", fmt.Errorf("command is required")
	}
	return jobResult(c.StartJob(ctx, input.EnvironmentID, apitypes.StartJobRequest{
		Command:        []string{"sh", "-c", input.Command},
		WorkingDir:     input.WorkingDir,
		TimeoutSeconds: input.TimeoutSeconds,
	}))
}

func (c *Client) dispatchListJobs(ctx context.Context, raw json.RawMessage) (string, error) {
	var input jobInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	if err := checkID("environment_id", input.EnvironmentID); err != nil {
		return "", err
	}
	return jobResult(c.ListJobs(ctx, input.EnvironmentID))
}

func (c *Client) dispatchGetJob(ctx context.Context, raw json.RawMessage) (string, error) {
	var input jobInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	if err := input.check(); err != nil {
		return "", err
	}
	return jobResult(c.GetJob(ctx, input.EnvironmentID, input.JobID))
}

func (c *Client) dispatchGetJobLogs(ctx context.Context, raw json.RawMessage) (string, error) {
	var input struct {
		jobInput
		Stream string `json:"stream"`
		Offset int64  `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	if err := input.check(); err != nil {
		return "", err
	}
	return jobResult(c.GetJobLogs(ctx, input.EnvironmentID, input.JobID, apitypes.JobLogsOptions{
		Stream: input.Stream, Offset: input.Offset, Limit: input.Limit,
	}))
}

func (c *Client) dispatchCancelJob(ctx context.Context, raw json.RawMessage) (string, error) {
	var input jobInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", fmt.Errorf("parse input: %w", err)
	}
	if err := input.check(); err != nil {
		return "", err
	}
	return jobResult(c.CancelJob(ctx, input.EnvironmentID, input.JobID))
}

var toolStartJob = ToolDefinition{
	Name:        "haas_start_job",
	Description: "Start a shell command in the background and return its job ID immediately. Use this instead of haas_exec for commands that take long. All processes the command starts are stopped when it ends.",
	InputSchema: schema(map[string]prop{
		"environment_id":  {Type: "string", Description: "The environment ID"},
		"command":         {Type: "string", Description: "Shell command to run (requires sh in the image)"},
		"working_dir":     {Type: "string", Description: "Working directory inside the container (default: container default)"},
		"timeout_seconds": {Type: "number", Description: "Stop the job after this many seconds (default: no limit)"},
	}, "environment_id", "command"),
}

var toolListJobs = ToolDefinition{
	Name:        "haas_list_jobs",
	Description: "List the background jobs of an environment with their states, newest first.",
	InputSchema: schema(map[string]prop{
		"environment_id": {Type: "string", Description: "The environment ID"},
	}, "environment_id"),
}

var toolGetJob = ToolDefinition{
	Name:        "haas_get_job",
	Description: "Get a background job's state and exit code. The job is finished unless its state is starting or running.",
	InputSchema: schema(map[string]prop{
		"environment_id": {Type: "string", Description: "The environment ID"},
		"job_id":         {Type: "string", Description: "The job ID"},
	}, "environment_id", "job_id"),
}

var toolGetJobLogs = ToolDefinition{
	Name:        "haas_get_job_logs",
	Description: "Read a background job's stdout or stderr. To continue, pass next_offset as offset. eof is true once the job has finished and everything was read.",
	InputSchema: schema(map[string]prop{
		"environment_id": {Type: "string", Description: "The environment ID"},
		"job_id":         {Type: "string", Description: "The job ID"},
		"stream":         {Type: "string", Description: "stdout (default) or stderr"},
		"offset":         {Type: "number", Description: "Byte position to read from (default: 0). For recent output, subtract from stdout_bytes or stderr_bytes in haas_get_job."},
		"limit":          {Type: "number", Description: "Maximum bytes to return (default: 65536)"},
	}, "environment_id", "job_id"),
}

var toolCancelJob = ToolDefinition{
	Name:        "haas_cancel_job",
	Description: "Ask a background job to stop, including all its processes. Returns before it has stopped; check with haas_get_job.",
	InputSchema: schema(map[string]prop{
		"environment_id": {Type: "string", Description: "The environment ID"},
		"job_id":         {Type: "string", Description: "The job ID"},
	}, "environment_id", "job_id"),
}
