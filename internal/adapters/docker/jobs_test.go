package docker

import (
	"archive/tar"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docker/docker/client"

	"haas/internal/adapters/docker/jobproto"
	"haas/internal/job"
)

func TestJudgeJob(t *testing.T) {
	code := func(n int) *int { return &n }
	running := &jobproto.Status{State: jobproto.Running, StartedMS: 1}
	exited := &jobproto.Status{State: jobproto.Exited, ExitCode: code(3), StartedMS: 1, FinishedMS: 5}
	for _, tc := range []struct {
		name           string
		known, running bool
		exit           int
		status         *jobproto.Status
		want           job.State
	}{
		{"alive, no status yet", true, true, 0, nil, job.Starting},
		{"alive", true, true, 0, running, job.Running},
		{"alive but file claims exit", true, true, 0, exited, job.Running},
		{"start failed, still exiting", true, true, 0, &jobproto.Status{State: jobproto.Failed}, job.Starting},
		{"ended", true, false, 3, exited, job.Exited},
		{"ended, Docker forgot", false, false, 0, exited, job.Exited},
		{"forged exit code", true, false, 137, exited, job.Lost},
		{"supervisor killed", true, false, 137, running, job.Lost},
		{"supervisor killed, Docker forgot", false, false, 0, running, job.Lost},
		{"no evidence", false, false, 0, nil, job.Lost},
		{"status file deleted", true, false, 0, nil, job.Lost},
		{"status never written", true, false, jobproto.ExitNotRun, nil, job.Failed},
		{"command not found", true, false, jobproto.ExitNotRun, &jobproto.Status{State: jobproto.Failed, Reason: "<b>injected</b>"}, job.Failed},
		{"cancelled before it ran", true, false, jobproto.ExitNotRun, &jobproto.Status{State: jobproto.Cancelled}, job.Cancelled},
	} {
		got := judge(tc.known, tc.running, tc.exit, tc.status)
		if got.State != tc.want || (got.ExitCode != nil) != (tc.want == job.Exited) || got.Error == "<b>injected</b>" {
			t.Errorf("%s: %+v", tc.name, got)
		}
		if (tc.want == job.Lost || tc.want == job.Failed) && got.Error == "" {
			t.Errorf("%s: unexplained", tc.name)
		}
	}
}

func TestSupervisorCommandKeepsArgumentsSeparate(t *testing.T) {
	command := []string{"-id=x", "; rm -rf /", "$(id)", ""}
	got := supervisorCommand(job.Spec{ID: "job_1", Command: command, WorkingDir: "/a b", Timeout: time.Minute, LogMaxBytes: 8 << 20, Prune: []string{"a", "b"}})
	i := slices.Index(got, "--")
	if i < 0 || !slices.Equal(got[i+1:], command) || got[2] != "-id=job_1" || !slices.Contains(got, "-segment=1048576") || !slices.Contains(got, "-dir=/a b") {
		t.Fatalf("%q", got)
	}
}

func TestInstallArchive(t *testing.T) {
	r, err := installArchive("job_1", []byte("binary"))
	if err != nil {
		t.Fatal(err)
	}
	modes := map[string]int64{}
	for tr := tar.NewReader(r); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		modes[h.Name] = h.Mode
	}
	if modes[".haas/supervisor"] != 0o755 || modes[".haas/jobs/job_1"] != 0o777 {
		t.Fatalf("%v", modes)
	}
}

// Docker holds the container's lock for as long as it copies a file out, even
// after the client is gone. Jobs must never request such a copy.
func TestJobReadsNeverUseArchiveCopy(t *testing.T) {
	var mu sync.Mutex
	execs := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/archive") && r.Method != http.MethodPut:
			t.Errorf("%s %s", r.Method, r.URL)
		case strings.HasSuffix(r.URL.Path, "/containers/c/exec"):
			execs++
			_, _ = io.WriteString(w, `{"Id":"read"}`)
			return
		case strings.HasSuffix(r.URL.Path, "/exec/job/json"):
			_, _ = io.WriteString(w, `{"ID":"job","Running":true,"Pid":7}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError) // the read cannot start
		_, _ = io.WriteString(w, `{"message":"no processes left"}`)
	}))
	defer srv.Close()
	cli, err := client.NewClientWithOpts(client.WithHost("tcp://"+srv.Listener.Addr().String()), client.WithVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{client: cli}
	// The job is alive according to Docker, even though its status is unreadable.
	if o, err := e.InspectJob(t.Context(), "c", "job_1", "job"); err != nil || o.State != job.Starting || o.Unstarted {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := e.ReadJobLog(t.Context(), "c", "job_1", "stdout", 0, 10); err == nil {
		t.Fatal("unreadable log reported as empty")
	}
	if execs != 2 {
		t.Fatalf("%d bounded reads", execs)
	}
}

func TestBoundedBuffer(t *testing.T) {
	b := boundedBuffer{limit: 3}
	if _, err := b.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("d")); err == nil || len(b.data) != 3 {
		t.Fatal("limit not applied")
	}
}
