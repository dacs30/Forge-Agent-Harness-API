package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/app"
	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
)

func TestJobsAPI(t *testing.T) {
	s, eng, l, cfg, mgr := testDeps()
	cfg.Jobs.MaxConcurrent = 1
	e := eng.(*engine.MockEngine)
	uid, _ := mgr.UserID(testAPIKey)
	seedEnv(t, s, "env", uid)
	seedEnv(t, s, "other", uid)
	router := app.NewHandler(s, e, l, cfg, mgr)
	do := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/v1/environments/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testAPIKey)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: want %d, got %d: %s", method, path, want, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if got := do("GET", "env/jobs", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatalf("empty list: %s", got)
	}
	for _, body := range []string{`{}`, `{"command":[]}`, `{"command":"ls"}`, `{"command":["a"],"timeout_seconds":-1}`, `{"command":["a"],"shell":true}`} {
		do("POST", "env/jobs", body, 400)
	}
	var job domain.Job
	if err := json.Unmarshal([]byte(do("POST", "env/jobs", `{"command":["sleep","9"],"timeout_seconds":60}`, 201)), &job); err != nil || job.State != domain.JobRunning {
		t.Fatalf("%+v %v", job, err)
	}
	do("POST", "env/jobs", `{"command":["a"]}`, 429)
	do("GET", "env/jobs/"+job.ID, "", 200)
	do("GET", "env/jobs/job_unknown", "", 404)
	do("GET", "other/jobs/"+job.ID, "", 404) // same user, wrong environment
	do("POST", "other/jobs/"+job.ID+"/cancel", "", 404)

	e.ReadJobLogFn = func(_ context.Context, container, id, stream string, offset int64, limit int) (domain.JobLogChunk, error) {
		if container != "container_env" || id != job.ID || stream != "stderr" || offset != 5 || limit != 100 {
			t.Errorf("wrong read: %s %s %s %d %d", container, id, stream, offset, limit)
		}
		return domain.JobLogChunk{Offset: 8, Data: []byte("hi"), End: 10}, nil
	}
	var logs domain.JobLogs
	if err := json.Unmarshal([]byte(do("GET", "env/jobs/"+job.ID+"/logs?stream=stderr&offset=5&limit=100", "", 200)), &logs); err != nil || logs.NextOffset != 10 || logs.SkippedBytes != 3 || logs.EOF {
		t.Fatalf("%+v %v", logs, err)
	}
	for _, q := range []string{"stream=../../etc/passwd", "offset=-1", "offset=x", "offset=9999999999999999", "limit=0", "limit=2000000", "limit=x"} {
		do("GET", "env/jobs/"+job.ID+"/logs?"+q, "", 400)
	}

	do("POST", "env/jobs/"+job.ID+"/cancel", "", 202)
	e.InspectJobFn = func(context.Context, string, string, string) (engine.JobObservation, error) {
		return engine.JobObservation{}, errors.New("docker down")
	}
	do("GET", "env/jobs/"+job.ID, "", 503)
	do("GET", "env/jobs", "", 503)
	code := 143
	e.InspectJobFn = func(context.Context, string, string, string) (engine.JobObservation, error) {
		return engine.JobObservation{JobResult: domain.JobResult{State: domain.JobCancelled, ExitCode: &code}}, nil
	}
	if got := do("POST", "env/jobs/"+job.ID+"/cancel", "", 200); !strings.Contains(got, `"state":"cancelled"`) || strings.Contains(got, "exec-") {
		t.Fatal(got)
	}
	e.CreateJobFn = func(context.Context, string, domain.JobSpec) (string, error) {
		return "", environment.ErrHelperUnavailable
	}
	do("POST", "env/jobs", `{"command":["a"]}`, 501)
	e.CreateJobFn = func(context.Context, string, domain.JobSpec) (string, error) { return "", errors.New("secret") }
	if got := do("POST", "env/jobs", `{"command":["a"]}`, 500); strings.Contains(got, "secret") {
		t.Fatalf("internal error exposed: %s", got)
	}
	do("DELETE", "env", "", 204)
	do("GET", "env/jobs/"+job.ID, "", 404)
	do("GET", "env/jobs", "", 404)
}

func TestJobs_OtherTenantsGet404(t *testing.T) {
	s := memory.New(time.Minute, time.Hour)
	cfg := config.Load()
	cfg.APIKeys = []string{tenantAKey, tenantBKey}
	mgr := auth.New(cfg.APIKeys)
	owner, _ := mgr.UserID(tenantBKey)
	seedEnv(t, s, "env", owner)
	if err := s.CreateJob(t.Context(), &domain.Job{ID: "job", EnvironmentID: "env", ExecID: "x", CreatedAt: time.Now(), JobResult: domain.JobResult{State: domain.JobRunning}}); err != nil {
		t.Fatal(err)
	}
	router := app.NewHandler(s, &engine.MockEngine{}, slog.Default(), cfg, mgr)
	for _, r := range [][2]string{{"POST", "/jobs"}, {"GET", "/jobs"}, {"GET", "/jobs/job"}, {"GET", "/jobs/job/logs"}, {"POST", "/jobs/job/cancel"}} {
		for key, endUser := range map[string]string{tenantAKey: "", tenantBKey: "someone-else"} {
			req := httptest.NewRequest(r[0], "/v1/environments/env"+r[1], strings.NewReader(`{"command":["a"]}`))
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("X-Haas-User-ID", endUser)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "environment not found") {
				t.Errorf("%s %s as %q: %d %s", r[0], r[1], endUser, w.Code, w.Body)
			}
		}
	}
	if job, err := s.GetJob(t.Context(), "env", "job"); err != nil || job.CancelRequestedAt != nil {
		t.Fatalf("job was touched: %+v %v", job, err)
	}
}
