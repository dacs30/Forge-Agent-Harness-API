package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"haas/pkg/apitypes"
)

func (s *Server) registerJobTools() {
	environment := mcp.WithString("environment_id", mcp.Required(), mcp.Description("The environment ID"))
	job := mcp.WithString("job_id", mcp.Required(), mcp.Description("The job ID"))

	s.mcp.AddTool(mcp.NewTool("haas_start_job",
		mcp.WithDescription("Start a command in the background and return its job ID immediately. Use this instead of haas_exec for commands that take long. All processes the command starts are stopped when it ends."),
		environment,
		mcp.WithString("command", mcp.Required(),
			mcp.Description("Command to run. Can be a shell string (e.g. 'make test 2>&1') or a JSON array (e.g. ['python', 'train.py'])")),
		mcp.WithString("working_dir", mcp.Description("Working directory inside the container (default: container default)")),
		mcp.WithNumber("timeout_seconds", mcp.Description("Stop the job after this many seconds (default: no limit)")),
		userIDParam,
	), s.handleStartJob)

	s.mcp.AddTool(mcp.NewTool("haas_list_jobs",
		mcp.WithDescription("List the background jobs of an environment with their states, newest first."),
		environment, userIDParam,
	), s.handleListJobs)

	s.mcp.AddTool(mcp.NewTool("haas_get_job",
		mcp.WithDescription("Get a background job's state and exit code. The job is finished unless its state is starting or running."),
		environment, job, userIDParam,
	), s.handleGetJob)

	s.mcp.AddTool(mcp.NewTool("haas_get_job_logs",
		mcp.WithDescription("Read a background job's stdout or stderr. To continue, pass next_offset as offset. eof is true once the job has finished and everything was read."),
		environment, job,
		mcp.WithString("stream", mcp.Description("stdout (default) or stderr"), mcp.Enum("stdout", "stderr")),
		mcp.WithNumber("offset", mcp.Description("Byte position to read from (default: 0). For recent output, subtract from stdout_bytes or stderr_bytes in haas_get_job.")),
		mcp.WithNumber("limit", mcp.Description("Maximum bytes to return (default: 65536)")),
		userIDParam,
	), s.handleGetJobLogs)

	s.mcp.AddTool(mcp.NewTool("haas_cancel_job",
		mcp.WithDescription("Ask a background job to stop, including all its processes. Returns before it has stopped; check with haas_get_job."),
		environment, job, userIDParam,
	), s.handleCancelJob)
}

// jobRequest calls the REST API and returns its JSON response as the result.
func (s *Server) jobRequest(ctx context.Context, req mcp.CallToolRequest, method, suffix string, body, out any) (*mcp.CallToolResult, error) {
	envID, err := req.RequireString("environment_id")
	if err != nil {
		return mcp.NewToolResultError("environment_id is required"), nil
	}
	resp, err := s.scopedClient(ctx, req).do(ctx, method, "/v1/environments/"+url.PathEscape(envID)+"/jobs"+suffix, body)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("job request failed: %s", err)), nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return mcp.NewToolResultError(fmt.Sprintf("job request failed: %s", readAPIError(resp))), nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return mcp.NewToolResultError("failed to decode job response"), nil
	}
	var text strings.Builder
	enc := json.NewEncoder(&text)
	enc.SetEscapeHTML(false) // keep log output readable for the model
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return mcp.NewToolResultError("failed to encode job"), nil
	}
	return mcp.NewToolResultText(text.String()), nil
}

func (s *Server) handleStartJob(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var command []string
	switch v := req.GetArguments()["command"].(type) {
	case string:
		command = []string{"sh", "-c", v}
	case []any:
		for _, item := range v {
			command = append(command, fmt.Sprintf("%v", item))
		}
	default:
		return mcp.NewToolResultError("command must be a string or array of strings"), nil
	}
	return s.jobRequest(ctx, req, http.MethodPost, "", apitypes.StartJobRequest{
		Command:        command,
		WorkingDir:     req.GetString("working_dir", ""),
		TimeoutSeconds: req.GetInt("timeout_seconds", 0),
	}, new(apitypes.Job))
}

func (s *Server) handleListJobs(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return s.jobRequest(ctx, req, http.MethodGet, "", nil, new([]*apitypes.Job))
}

func (s *Server) handleGetJob(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := req.RequireString("job_id")
	if err != nil || id == "" {
		return mcp.NewToolResultError("job_id is required"), nil
	}
	return s.jobRequest(ctx, req, http.MethodGet, "/"+url.PathEscape(id), nil, new(apitypes.Job))
}

func (s *Server) handleGetJobLogs(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := req.RequireString("job_id")
	if err != nil || id == "" {
		return mcp.NewToolResultError("job_id is required"), nil
	}
	query := url.Values{"stream": {req.GetString("stream", "stdout")}}
	query.Set("offset", strconv.FormatInt(int64(req.GetFloat("offset", 0)), 10))
	if limit := req.GetInt("limit", 0); limit != 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	return s.jobRequest(ctx, req, http.MethodGet, "/"+url.PathEscape(id)+"/logs?"+query.Encode(), nil, new(apitypes.JobLogs))
}

func (s *Server) handleCancelJob(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	id, err := req.RequireString("job_id")
	if err != nil || id == "" {
		return mcp.NewToolResultError("job_id is required"), nil
	}
	return s.jobRequest(ctx, req, http.MethodPost, "/"+url.PathEscape(id)+"/cancel", nil, new(apitypes.Job))
}
