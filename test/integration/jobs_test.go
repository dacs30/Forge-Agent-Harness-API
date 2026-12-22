//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/client"
	_ "modernc.org/sqlite"

	"haas/internal/adapters/docker"
	"haas/internal/adapters/storage/sqlstore"
	"haas/internal/app"
	"haas/internal/environment"
	backgroundjob "haas/internal/job"
	"haas/internal/lifecycle"
	"haas/internal/platform/auth"
	"haas/internal/platform/config"
	"haas/pkg/apitypes"
	"haas/pkg/sdk"
	"haas/test/testutil"
)

const (
	alpineImage = "alpine:latest"
	debianImage = "debian:bookworm-slim"
)

// jobServer is a HaaS server on a SQLite file that can be restarted.
type jobServer struct {
	t     *testing.T
	cfg   *config.Config
	db    *sql.DB
	store *sqlstore.Store
	eng   *docker.Engine
	http  *httptest.Server
	*sdk.Client
}

func newJobServer(t *testing.T, configure func(*config.Config)) *jobServer {
	t.Helper()
	testutil.SkipIfNoDocker(t)
	cfg := config.Load()
	cfg.APIKeys = []string{integrationAPIKey}
	cfg.DeploymentID = "jobs-test-" + strings.ReplaceAll(t.Name(), "/", "-") + fmt.Sprint(time.Now().UnixNano())
	cfg.DBURL = filepath.Join(t.TempDir(), "haas.db")
	cfg.Jobs.CancelGrace = 2 * time.Second
	if configure != nil {
		configure(cfg)
	}
	s := &jobServer{t: t, cfg: cfg}
	s.start()
	t.Cleanup(s.stop)
	return s
}

func (s *jobServer) start() {
	s.t.Helper()
	var err error
	if s.db, err = sql.Open("sqlite", s.cfg.DBURL); err != nil {
		s.t.Fatal(err)
	}
	if s.store, err = sqlstore.New(s.db, "sqlite", s.cfg.IdleTimeout, s.cfg.MaxLifetime); err != nil {
		s.t.Fatal(err)
	}
	if s.eng, err = docker.New(s.cfg, slog.Default()); err != nil {
		s.t.Fatal(err)
	}
	if err := lifecycle.Reconcile(s.t.Context(), s.store, s.eng, true); err != nil {
		s.t.Fatal(err)
	}
	s.http = httptest.NewServer(app.NewHandler(s.store, s.eng, slog.Default(), s.cfg, auth.New(s.cfg.APIKeys)))
	s.Client = sdk.New(s.http.URL, integrationAPIKey)
}

func (s *jobServer) stop() {
	s.http.Close()
	_ = s.db.Close()
}

func (s *jobServer) restart() { s.t.Helper(); s.stop(); s.start() }

func (s *jobServer) env(image string) string {
	s.t.Helper()
	env, err := s.CreateEnvironment(s.t.Context(), apitypes.CreateEnvironmentRequest{Image: image, CPU: 1, MemoryMB: 256})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		// Cleanups run last-in first-out, so the server is still up.
		if err := s.DestroyEnvironment(context.Background(), env.ID); err != nil && !strings.Contains(err.Error(), "not found") {
			s.t.Errorf("destroy %s: %v", env.ID, err)
		}
	})
	return env.ID
}

func (s *jobServer) job(envID string, timeout int, command ...string) *apitypes.Job {
	s.t.Helper()
	job, err := s.StartJob(s.t.Context(), envID, apitypes.StartJobRequest{Command: command, TimeoutSeconds: timeout})
	if err != nil {
		s.t.Fatal(err)
	}
	return job
}

func (s *jobServer) wait(envID, jobID string) *apitypes.Job {
	s.t.Helper()
	var job *apitypes.Job
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		var err error
		if job, err = s.GetJob(s.t.Context(), envID, jobID); err != nil {
			s.t.Fatal(err)
		}
		if job.Finished() {
			return job
		}
	}
	s.t.Fatalf("job did not finish: %+v", job)
	return nil
}

func (s *jobServer) logs(envID, jobID, stream string) (string, int64) {
	s.t.Helper()
	var out strings.Builder
	var offset, skipped int64
	for range 1000 {
		l, err := s.GetJobLogs(s.t.Context(), envID, jobID, apitypes.JobLogsOptions{Stream: stream, Offset: offset, Limit: 1 << 20})
		if err != nil {
			s.t.Fatal(err)
		}
		out.WriteString(l.Data)
		skipped += l.SkippedBytes
		offset = l.NextOffset
		if l.EOF {
			return out.String(), skipped
		}
	}
	s.t.Fatal("log never reached eof")
	return "", 0
}

func (s *jobServer) waitLog(envID, jobID, text string) {
	s.t.Helper()
	for range 100 {
		l, err := s.GetJobLogs(s.t.Context(), envID, jobID, apitypes.JobLogsOptions{})
		if err != nil {
			s.t.Fatal(err)
		}
		if strings.Contains(l.Data, text) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.t.Fatalf("log never contained %q", text)
}

// processes reads the process list from inside the container, without ps.
func (s *jobServer) processes(envID string) string {
	s.t.Helper()
	r, err := s.Exec(s.t.Context(), envID, apitypes.ExecRequest{Command: []string{"sh", "-c",
		`for p in /proc/[0-9]*; do echo "$(tr '\0' ' ' < $p/cmdline) [$(sed 's/.*) //' $p/stat | cut -d' ' -f1)]"; done 2>/dev/null`}})
	if err != nil {
		s.t.Fatal(err)
	}
	return r.Stdout
}

func wantExit(t *testing.T, job *apitypes.Job, state string, code int) {
	t.Helper()
	if job.State != state || job.ExitCode == nil || *job.ExitCode != code || job.FinishedAt == nil || job.StartedAt == nil {
		t.Fatalf("want %s with exit code %d, got %+v", state, code, job)
	}
}

func TestJobs_Images(t *testing.T) {
	t.Parallel()
	for _, image := range []string{alpineImage, debianImage} {
		t.Run(image, func(t *testing.T) {
			s := newJobServer(t, nil)
			env := s.env(image)

			// The job outlives the request that started it, including its connection.
			began := time.Now()
			job := s.job(env, 0, "sh", "-c", "echo out; echo err >&2; sleep 3; echo later; exit 7")
			if time.Since(began) > 2*time.Second || job.State != apitypes.JobRunning {
				t.Fatalf("start blocked or not running: %+v", job)
			}
			s.http.CloseClientConnections()
			s.waitLog(env, job.ID, "out")
			wantExit(t, s.wait(env, job.ID), apitypes.JobExited, 7)
			if out, _ := s.logs(env, job.ID, "stdout"); out != "out\nlater\n" {
				t.Fatalf("stdout %q", out)
			}
			if out, _ := s.logs(env, job.ID, "stderr"); out != "err\n" {
				t.Fatalf("stderr %q", out)
			}

			// Cancel reaches children, a new session and a daemonized orphan.
			job = s.job(env, 0, "sh", "-c", "sleep 1111 & setsid sleep 2222 & (setsid sleep 3333 &) ; echo ready; wait")
			s.waitLog(env, job.ID, "ready")
			time.Sleep(300 * time.Millisecond)
			if p := s.processes(env); !strings.Contains(p, "1111") || !strings.Contains(p, "2222") || !strings.Contains(p, "3333") {
				t.Fatalf("children not running: %s", p)
			}
			for range 2 { // idempotent
				if _, err := s.CancelJob(t.Context(), env, job.ID); err != nil {
					t.Fatal(err)
				}
			}
			wantExit(t, s.wait(env, job.ID), apitypes.JobCancelled, 143)
			if p := s.processes(env); strings.Contains(p, "111") || strings.Contains(p, "222") || strings.Contains(p, "333") || strings.Contains(p, "[Z]") {
				t.Fatalf("processes or zombies left after cancel: %s", p)
			}
			if again, err := s.CancelJob(t.Context(), env, job.ID); err != nil || again.State != apitypes.JobCancelled {
				t.Fatalf("cancel of finished job: %+v %v", again, err)
			}

			// TERM is ignored: KILL follows after the grace period.
			job = s.job(env, 0, "sh", "-c", "trap '' TERM; echo ready; while :; do sleep 1; done")
			s.waitLog(env, job.ID, "ready")
			if _, err := s.CancelJob(t.Context(), env, job.ID); err != nil {
				t.Fatal(err)
			}
			job = s.wait(env, job.ID)
			wantExit(t, job, apitypes.JobCancelled, 137)
			if took := job.FinishedAt.Sub(*job.CancelRequestedAt); took < 1500*time.Millisecond || took > 10*time.Second {
				t.Fatalf("grace period not respected: %s", took)
			}

			// A graceful handler's own exit code is kept.
			job = s.job(env, 0, "sh", "-c", "trap 'exit 3' TERM; echo ready; while :; do sleep 0.1; done")
			s.waitLog(env, job.ID, "ready")
			if _, err := s.CancelJob(t.Context(), env, job.ID); err != nil {
				t.Fatal(err)
			}
			wantExit(t, s.wait(env, job.ID), apitypes.JobCancelled, 3)
		})
	}
}

func TestJobs_OutcomesAndArguments(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(alpineImage)

	wantExit(t, s.wait(env, s.job(env, 1, "sleep", "60").ID), apitypes.JobTimedOut, 143)
	job := s.wait(env, s.job(env, 0, "sh", "-c", "kill -9 $$").ID)
	wantExit(t, job, apitypes.JobExited, 137)
	if job.Signal != 9 {
		t.Fatalf("signal %d", job.Signal)
	}
	if job = s.job(env, 0, "no-such-command"); job.State != apitypes.JobFailed || !strings.Contains(job.Error, "not found") || job.ExitCode != nil {
		t.Fatalf("missing command: %+v", job)
	}
	job, err := s.StartJob(t.Context(), env, apitypes.StartJobRequest{Command: []string{"true"}, WorkingDir: "/missing"})
	if err != nil || job.State != apitypes.JobFailed || !strings.Contains(job.Error, "working_dir") {
		t.Fatalf("missing dir: %+v %v", job, err)
	}
	// Arguments reach the command untouched.
	args := []string{"$(id)", "; id", "-grace=0", "a b", "'\"", "é\n"}
	job = s.wait(env, s.job(env, 0, append([]string{"printf", "%s|"}, args...)...).ID)
	if out, _ := s.logs(env, job.ID, "stdout"); out != strings.Join(args, "|")+"|" {
		t.Fatalf("arguments changed: %q", out)
	}
	// Leftovers of a naturally ending command are cleaned up, keeping its code.
	job = s.wait(env, s.job(env, 0, "sh", "-c", "(setsid sleep 4444 &); exit 5").ID)
	wantExit(t, job, apitypes.JobExited, 5)
	if p := s.processes(env); strings.Contains(p, "4444") {
		t.Fatalf("leftover process: %s", p)
	}
	jobs, err := s.ListJobs(t.Context(), env)
	if err != nil || len(jobs) != 6 || jobs[0].ID != job.ID {
		t.Fatalf("list: %d %v", len(jobs), err)
	}
}

func TestJobs_LogLimit(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, func(c *config.Config) { c.Jobs.LogMaxMB = 1 })
	env := s.env(alpineImage)
	// 8 MB, eight times the limit, then a marker. The job must not block or die.
	job := s.wait(env, s.job(env, 60, "sh", "-c", "seq -w 1 1000000; echo END").ID)
	wantExit(t, job, apitypes.JobExited, 0)
	const total = 8_000_000 + 4
	if job.StdoutBytes != total {
		t.Fatalf("stdout_bytes %d", job.StdoutBytes)
	}
	out, skipped := s.logs(env, job.ID, "stdout")
	if int64(len(out))+skipped != total || len(out) > 1<<20 || len(out) < 7<<17 {
		t.Fatalf("retained %d, skipped %d", len(out), skipped)
	}
	if !strings.HasSuffix(out, "\n0999999\n1000000\nEND\n") {
		t.Fatalf("tail lost: %q", out[len(out)-40:])
	}
	du, err := s.Exec(t.Context(), env, apitypes.ExecRequest{Command: []string{"du", "-k", "-d0", "/.haas/jobs"}})
	if err != nil {
		t.Fatal(err)
	}
	var kb int
	if _, err := fmt.Sscan(du.Stdout, &kb); err != nil || kb > 1100 {
		t.Fatalf("disk use %q %v", du.Stdout, err)
	}
	// Following a job while it rotates never repeats or misorders output.
	job = s.job(env, 60, "sh", "-c", "for i in 1 2 3 4 5 6; do seq -w 1 100000; sleep 0.2; done")
	var offset int64
	for {
		l, err := s.GetJobLogs(t.Context(), env, job.ID, apitypes.JobLogsOptions{Offset: offset, Limit: 100_000})
		if err != nil {
			t.Fatal(err)
		}
		if l.Offset != offset+l.SkippedBytes || l.NextOffset != l.Offset+int64(len(l.Data)) {
			t.Fatalf("inconsistent range %+v", l)
		}
		for i := range len(l.Data) / 7 * 7 {
			at := (l.Offset + int64(i)) % 700_000
			if want := fmt.Sprintf("%06d\n", at/7+1)[at%7]; l.Data[i] != want {
				t.Fatalf("wrong byte at %d", l.Offset+int64(i))
			}
		}
		offset = l.NextOffset
		if l.EOF {
			break
		}
	}
	if offset != 6*700_000 {
		t.Fatalf("ended at %d", offset)
	}
}

func TestJobs_ServerRestart(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(alpineImage)
	long := s.job(env, 0, "sh", "-c", "while :; do echo tick; sleep 0.2; done")
	short := s.job(env, 0, "sh", "-c", "sleep 1; echo during; exit 9")

	s.stop() // both change while no server is running
	time.Sleep(2 * time.Second)
	s.start()

	wantExit(t, s.wait(env, short.ID), apitypes.JobExited, 9)
	if out, _ := s.logs(env, short.ID, "stdout"); out != "during\n" {
		t.Fatalf("output during downtime lost: %q", out)
	}
	job, err := s.GetJob(t.Context(), env, long.ID)
	if err != nil || job.State != apitypes.JobRunning || job.StdoutBytes < 40 {
		t.Fatalf("running job lost: %+v %v", job, err)
	}
	if _, err := s.CancelJob(t.Context(), env, long.ID); err != nil {
		t.Fatal(err)
	}
	wantExit(t, s.wait(env, long.ID), apitypes.JobCancelled, 143)
	s.restart()
	if job, err = s.GetJob(t.Context(), env, long.ID); err != nil || job.State != apitypes.JobCancelled {
		t.Fatalf("final state not kept: %+v %v", job, err)
	}
}

func TestJobs_ReaperAfterRestart(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, func(c *config.Config) { c.IdleTimeout = time.Second })
	env := s.env(alpineImage)
	job := s.job(env, 0, "sleep", "600")
	s.restart()
	time.Sleep(3 * time.Second)
	expired, err := s.store.ListExpired(t.Context())
	if err != nil || len(expired) != 1 {
		t.Fatalf("environment should be an idle candidate: %d %v", len(expired), err)
	}
	active, err := backgroundjob.NewService(environment.NewService(s.store, slog.Default()), s.store, s.eng, slog.Default(), s.cfg.Jobs).Active(t.Context(), expired[0])
	if err != nil || !active {
		t.Fatalf("running job not seen after restart: %v %v", active, err)
	}
	if err := s.DestroyEnvironment(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetJob(t.Context(), env, job.ID); err == nil || !strings.Contains(err.Error(), "environment not found") {
		t.Fatalf("after destroy: %v", err)
	}
}

// docker exec can fail at the PID limit. Status and cancel must work all the same.
func TestJobs_CancelAtPIDLimit(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(debianImage)
	for name, script := range map[string]string{
		// Bash retries a failed fork for about 15 seconds without giving up its
		// own PID, so no slot is free while the test looks.
		"full":      `exec bash -c 'echo ready; while :; do sleep 100 & done' 2>/dev/null`,
		"fork bomb": `echo ready; f() { f & f & sleep 100; }; while :; do f; done`,
	} {
		job := s.job(env, 0, "sh", "-c", script)
		time.Sleep(6 * time.Second) // past the time in which it may read as starting
		if name == "full" {
			// Exec may or may not start here. If it does, the cgroup must be full.
			r, err := s.Exec(t.Context(), env, apitypes.ExecRequest{Command: []string{"cat", "/sys/fs/cgroup/pids.current"}})
			var pids int
			if err == nil && r.ExitCode == "0" {
				if _, err := fmt.Sscan(r.Stdout, &pids); err != nil || pids < 256 {
					t.Fatalf("test did not reach the PID limit: %q", r.Stdout)
				}
			}
			_, err = s.GetJobLogs(t.Context(), env, job.ID, apitypes.JobLogsOptions{})
			if err != nil && !strings.Contains(err.Error(), "unavailable") {
				t.Fatalf("logs at the PID limit: %v", err)
			}
			t.Logf("at the PID limit: %d pids seen by exec, log read error: %v", pids, err)
		}
		if job, err := s.GetJob(t.Context(), env, job.ID); err != nil || job.State != apitypes.JobRunning {
			t.Fatalf("%s: status: %+v %v", name, job, err)
		}
		if _, err := s.CancelJob(t.Context(), env, job.ID); err != nil {
			t.Fatal(err)
		}
		if job = s.wait(env, job.ID); job.State != apitypes.JobCancelled {
			t.Fatalf("%s: %+v", name, job)
		}
		if out, _ := s.logs(env, job.ID, "stdout"); out != "ready\n" {
			t.Fatalf("%s: log after the limit cleared: %q", name, out)
		}
		if p := s.processes(env); strings.Contains(p, "sleep 100") {
			t.Fatalf("%s: survivors: %s", name, p)
		}
	}
}

func TestJobs_Tampering(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(alpineImage)
	sh := func(script string) {
		t.Helper()
		if r, err := s.Exec(t.Context(), env, apitypes.ExecRequest{Command: []string{"sh", "-c", script}}); err != nil || r.ExitCode != "0" {
			t.Fatalf("%s: %+v %v", script, r, err)
		}
	}
	// A forged result cannot end a job that Docker says is running.
	job := s.job(env, 0, "sleep", "600")
	dir := "/.haas/jobs/" + job.ID
	sh(`printf '%-1024s' '{"state":"exited","exit_code":0,"started_ms":1,"segment_size":524288}' > ` + dir + "/status")
	if job, _ = s.GetJob(t.Context(), env, job.ID); job == nil || job.State != apitypes.JobRunning {
		t.Fatalf("forged result accepted: %+v", job)
	}
	// Killing the supervisor takes the command with it and is reported honestly.
	sh(`for p in /proc/[0-9]*; do [ "$(cat $p/comm 2>/dev/null)" = supervisor ] && kill -9 ${p#/proc/}; done; true`)
	if job = s.wait(env, job.ID); job.State != apitypes.JobLost || job.ExitCode != nil || job.Error == "" {
		t.Fatalf("killed supervisor: %+v", job)
	}
	if p := s.processes(env); strings.Contains(p, "sleep 600") && !strings.Contains(p, "[Z]") {
		t.Fatalf("command survived its supervisor: %s", p)
	}
	// Log files may be anything. None of this may hang, follow links or grow.
	job = s.wait(env, s.job(env, 0, "echo", "hello").ID)
	log := "/.haas/jobs/" + job.ID + "/stdout.0"
	for _, script := range []string{"ln -sf /etc/passwd " + log, "rm " + log + "; mkfifo " + log, "rm " + log + "; mkdir " + log} {
		sh(script)
		if out, _ := s.logs(env, job.ID, "stdout"); out != "" {
			t.Fatalf("%s: read %q", script, out)
		}
	}
	// A sparse file far larger than the log is read only up to the log's bounds,
	// and leaves the container usable.
	sh("rm -r " + log + "; truncate -s 48M " + log)
	if out, _ := s.logs(env, job.ID, "stdout"); len(out) > 512<<10 {
		t.Fatalf("sparse file: read %d bytes", len(out))
	}
	sh("rm " + log)
	// A supervisor that was overwritten is replaced when it is next needed.
	sh("echo broken > /.haas/supervisor")
	if _, err := s.GetJobLogs(t.Context(), env, job.ID, apitypes.JobLogsOptions{}); err != nil {
		t.Fatalf("overwritten supervisor: %v", err)
	}
	// Even a job that deletes HaaS's directory gets its result recorded.
	job = s.wait(env, s.job(env, 0, "sh", "-c", "rm -rf /.haas; exit 4").ID)
	wantExit(t, job, apitypes.JobExited, 4)
}

func TestJobs_NonRootLimitsAndPruning(t *testing.T) {
	t.Parallel()
	testutil.SkipIfNoDocker(t)
	// Build a non-root image without a shell from Alpine's busybox.
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Close() }()
	tag := fmt.Sprintf("haas-jobs-test-%d:nonroot", time.Now().UnixNano())
	buildImage(t, cli, tag, "FROM alpine:latest\nRUN rm /bin/sh /bin/ash\nUSER 65534:65534\n")

	s := newJobServer(t, func(c *config.Config) { c.Jobs.MaxConcurrent, c.Jobs.Retention = 1, 2 })
	env := s.env(tag)
	var jobs []*apitypes.Job
	for i := range 4 {
		job := s.wait(env, s.job(env, 0, "id", "-u").ID)
		wantExit(t, job, apitypes.JobExited, 0)
		if out, _ := s.logs(env, job.ID, "stdout"); out != "65534\n" {
			t.Fatalf("job %d: %q", i, out)
		}
		jobs = append(jobs, job)
	}
	if _, err := s.GetJob(t.Context(), env, jobs[0].ID); err == nil {
		t.Fatal("oldest job was not pruned")
	}
	files, err := s.Exec(t.Context(), env, apitypes.ExecRequest{Command: []string{"ls", "/.haas/jobs"}})
	if err != nil || strings.Contains(files.Stdout, jobs[0].ID) || !strings.Contains(files.Stdout, jobs[1].ID) {
		t.Fatalf("files after pruning: %q %v", files.Stdout, err)
	}
	running := s.job(env, 0, "sleep", "600")
	if _, err := s.StartJob(t.Context(), env, apitypes.StartJobRequest{Command: []string{"true"}}); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("limit not enforced: %v", err)
	}
	if _, err := s.CancelJob(t.Context(), env, running.ID); err != nil {
		t.Fatal(err)
	}
	wantExit(t, s.wait(env, running.ID), apitypes.JobCancelled, 143)
}

// Docker forgets finished execs after minutes. Simulate that with an unknown
// exec ID: the state must come from the container instead.
func TestJobs_ExecForgotten(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(alpineImage)
	running, done := s.job(env, 0, "sleep", "600"), s.job(env, 0, "sh", "-c", "exit 6")
	time.Sleep(500 * time.Millisecond)
	row, err := s.store.Get(t.Context(), env, "")
	if err != nil {
		t.Fatal(err)
	}
	const forgotten = "0123456789012345678901234567890123456789012345678901234567890123"
	if o, err := s.eng.InspectJob(t.Context(), row.ContainerID, running.ID, forgotten); err != nil || o.State != "running" {
		t.Fatalf("running: %+v %v", o, err)
	}
	if o, err := s.eng.InspectJob(t.Context(), row.ContainerID, done.ID, forgotten); err != nil || o.State != "exited" || *o.ExitCode != 6 {
		t.Fatalf("done: %+v %v", o, err)
	}
	if o, err := s.eng.InspectJob(t.Context(), row.ContainerID, "job_missing", forgotten); err != nil || o.State != "lost" {
		t.Fatalf("missing: %+v %v", o, err)
	}
}

func TestJobs_RawHTTP(t *testing.T) {
	t.Parallel()
	s := newJobServer(t, nil)
	env := s.env(alpineImage)
	post := func(path, body string) int {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.http.URL+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+integrationAPIKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	jobs := "/v1/environments/" + env + "/jobs"
	if code := post(jobs, `{"command":["sleep","600"]}`); code != http.StatusCreated {
		t.Fatalf("start: %d", code)
	}
	list, err := s.ListJobs(t.Context(), env)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if code := post(jobs+"/"+list[0].ID+"/cancel", ""); code != http.StatusAccepted {
		t.Fatalf("cancel: %d", code)
	}
	s.wait(env, list[0].ID)
	if code := post(jobs+"/"+list[0].ID+"/cancel", ""); code != http.StatusOK {
		t.Fatalf("second cancel: %d", code)
	}
}
