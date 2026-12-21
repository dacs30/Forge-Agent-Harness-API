package mcpserver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestJobTools(t *testing.T) {
	var got string
	status, response := http.StatusOK, `{"id":"job_1","state":"running","data":"<ok>"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.RequestURI() + " " + string(body)
		if r.Header.Get("X-Haas-User-ID") != "alice" {
			t.Error("user not forwarded")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	defer srv.Close()
	s := New(srv.URL, []string{"key"})
	call := func(handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) *mcp.CallToolResult {
		t.Helper()
		args["user_id"] = "alice"
		result, err := handler(t.Context(), mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	check := func(result *mcp.CallToolResult, request, text string) {
		t.Helper()
		if result.IsError || got != request || !strings.Contains(toolResultText(t, result), text) {
			t.Fatalf("sent %q, returned %+v", got, result)
		}
	}
	check(call(s.handleStartJob, map[string]any{"environment_id": "e", "command": "a b"}), `POST /v1/environments/e/jobs {"command":["sh","-c","a b"]}`, "job_1")
	check(call(s.handleStartJob, map[string]any{"environment_id": "e", "command": []any{"a", "b"}, "timeout_seconds": 3.0}), `POST /v1/environments/e/jobs {"command":["a","b"],"timeout_seconds":3}`, "job_1")
	check(call(s.handleGetJob, map[string]any{"environment_id": "e", "job_id": "j"}), "GET /v1/environments/e/jobs/j ", "running")
	check(call(s.handleGetJobLogs, map[string]any{"environment_id": "e", "job_id": "j", "offset": 5e9}), "GET /v1/environments/e/jobs/j/logs?offset=5000000000&stream=stdout ", "<ok>")
	check(call(s.handleCancelJob, map[string]any{"environment_id": "e", "job_id": "j"}), "POST /v1/environments/e/jobs/j/cancel ", "running")
	response = `[]`
	check(call(s.handleListJobs, map[string]any{"environment_id": "e"}), "GET /v1/environments/e/jobs ", "[]")

	if !call(s.handleGetJob, map[string]any{"environment_id": "e"}).IsError || !call(s.handleStartJob, map[string]any{"environment_id": "e"}).IsError {
		t.Fatal("missing argument accepted")
	}
	status, response = http.StatusNotFound, `{"error":"job not found","code":404}`
	if r := call(s.handleGetJob, map[string]any{"environment_id": "e", "job_id": "j"}); !r.IsError || !strings.Contains(fmt.Sprint(r.Content), "job not found") {
		t.Fatalf("%+v", r)
	}
}
