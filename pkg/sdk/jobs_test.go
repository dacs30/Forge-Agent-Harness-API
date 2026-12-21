package sdk

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJobTools(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.RequestURI() + " " + string(body)
		if r.Header.Get("X-Haas-User-ID") != "alice" {
			t.Error("user not forwarded")
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/logs"):
			_, _ = io.WriteString(w, `{"data":"<ok>","next_offset":4,"eof":true}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs"):
			_, _ = io.WriteString(w, `[{"id":"job_1","state":"running"}]`)
		case strings.HasSuffix(r.URL.Path, "/cancel"):
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job_1","state":"running"}`)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"job_1","state":"running"}`)
		default:
			_, _ = io.WriteString(w, `{"id":"job_1","state":"exited","exit_code":0}`)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "key").ForUser("alice")
	for _, tc := range []struct{ tool, input, request, result string }{
		{"haas_start_job", `{"environment_id":"e","command":"make 2>&1","timeout_seconds":5}`, `POST /v1/environments/e/jobs {"command":["sh","-c","make 2\u003e\u00261"],"timeout_seconds":5}`, "job_1"},
		{"haas_list_jobs", `{"environment_id":"e"}`, "GET /v1/environments/e/jobs ", "job_1"},
		{"haas_get_job", `{"environment_id":"e","job_id":"j"}`, "GET /v1/environments/e/jobs/j ", `"exit_code": 0`},
		{"haas_get_job", `{"environment_id":"e","job_id":"../../x"}`, "GET /v1/environments/e/jobs/..%2F..%2Fx ", "job_1"},
		{"haas_get_job_logs", `{"environment_id":"e","job_id":"j","stream":"stderr","offset":7,"limit":9}`, "GET /v1/environments/e/jobs/j/logs?limit=9&offset=7&stream=stderr ", "<ok>"},
		{"haas_cancel_job", `{"environment_id":"e","job_id":"j"}`, "POST /v1/environments/e/jobs/j/cancel ", "running"},
	} {
		out, err := c.Dispatch(t.Context(), tc.tool, json.RawMessage(tc.input))
		if err != nil || got != tc.request || !strings.Contains(out, tc.result) {
			t.Errorf("%s: sent %q, returned %q, %v", tc.tool, got, out, err)
		}
	}
}
