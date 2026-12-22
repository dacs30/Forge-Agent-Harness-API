package job_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/job"
)

type jobFixture struct {
	*job.Service
	store   *memory.Store
	engine  *engine.MockEngine
	mu      sync.Mutex
	results map[string]job.Result // what the engine observes; default running
	cancels []string
	specs   []job.Spec
}

func newService(f *jobFixture, limits job.Limits) *job.Service {
	return job.NewService(environment.NewService(f.store, nil), f.store, f.engine, nil, limits)
}

func newJobFixture(t *testing.T, limits job.Limits) *jobFixture {
	t.Helper()
	f := &jobFixture{store: memory.New(10*time.Minute, time.Hour), engine: &engine.MockEngine{}, results: map[string]job.Result{}}
	f.engine.CreateJobFn = func(_ context.Context, _ string, spec job.Spec) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.specs = append(f.specs, spec)
		return "exec-" + spec.ID, nil
	}
	f.engine.InspectJobFn = func(_ context.Context, _, id, _ string) (job.Observation, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r, ok := f.results[id]; ok {
			return job.Observation{Result: r}, nil
		}
		return job.Observation{Result: job.Result{State: job.Running}}, nil
	}
	f.engine.CancelJobFn = func(_ context.Context, _, id string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.cancels = append(f.cancels, id)
		return nil
	}
	now := time.Now()
	if err := f.store.Create(t.Context(), &environment.Environment{ID: "env", UserID: "user", ContainerID: "c", Status: environment.StatusRunning, CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	f.Service = newService(f, limits)
	return f
}

func (f *jobFixture) start(t *testing.T) *job.Job {
	t.Helper()
	j, err := f.Start(t.Context(), "env", "user", job.StartRequest{Command: []string{"cmd"}})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func (f *jobFixture) end(id string, state job.State, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results[id] = job.Result{State: state, ExitCode: &code}
}

func TestJob_TerminalStateNeverChanges(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	j := f.start(t)
	if j.State != job.Running {
		t.Fatalf("%+v", j)
	}
	f.end(j.ID, job.Exited, 7)
	var readers sync.WaitGroup
	for range 20 {
		readers.Go(func() {
			if got, err := f.Get(t.Context(), "env", "user", j.ID); err != nil || got.State != job.Exited || *got.ExitCode != 7 {
				t.Errorf("%+v %v", got, err)
			}
		})
	}
	readers.Wait()
	// Whatever the container says later is ignored, and so is a late cancel.
	f.end(j.ID, job.Exited, 0)
	got, err := f.Cancel(t.Context(), "env", "user", j.ID)
	if err != nil || got.State != job.Exited || *got.ExitCode != 7 || got.CancelRequestedAt != nil || len(f.cancels) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestJob_StaleObserverCannotOverwriteResult(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	j := f.start(t)
	env, _ := f.store.Get(t.Context(), "env", "user")
	stale, _ := f.store.GetJob(t.Context(), "env", j.ID)
	f.end(j.ID, job.Cancelled, 143)
	if _, err := f.Get(t.Context(), "env", "user", j.ID); err != nil {
		t.Fatal(err)
	}
	f.end(j.ID, job.Lost, 0)
	if got, err := f.Refresh(t.Context(), env, stale); err != nil || got.State != job.Cancelled {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestJob_CancelIsStoredAndRedelivered(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	j := f.start(t)
	deliver := f.engine.CancelJobFn
	f.engine.CancelJobFn = func(context.Context, string, string) error { return errors.New("docker down") }
	if _, err := f.Cancel(t.Context(), "env", "user", j.ID); !errors.Is(err, job.ErrUnavailable) {
		t.Fatal(err)
	}
	f.engine.CancelJobFn = deliver
	// A new service, as after a restart, completes the delivery on a read.
	restarted := newService(f, job.Limits{})
	got, err := restarted.Get(t.Context(), "env", "user", j.ID)
	if err != nil || got.CancelRequestedAt == nil || got.State != job.Running || !slices.Equal(f.cancels, []string{j.ID}) {
		t.Fatalf("%+v %v %v", got, err, f.cancels)
	}
}

func TestJob_ObservationFailureIsNotAState(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	j := f.start(t)
	f.engine.InspectJobFn = func(context.Context, string, string, string) (job.Observation, error) {
		return job.Observation{}, errors.New("docker down")
	}
	if _, err := f.Get(t.Context(), "env", "user", j.ID); !errors.Is(err, job.ErrUnavailable) {
		t.Fatal(err)
	}
	env, _ := f.store.Get(t.Context(), "env", "user")
	if active, err := f.Active(t.Context(), env); err == nil || active {
		t.Fatal("unknown activity must be an error")
	}
}

func TestJob_FailedStartLeavesNoRecord(t *testing.T) {
	rejected := errors.Join(job.ErrNotStarted, errors.New("secret command"))
	for name, breakEngine := range map[string]func(*engine.MockEngine){
		"create": func(e *engine.MockEngine) {
			e.CreateJobFn = func(context.Context, string, job.Spec) (string, error) { return "", errors.New("no space") }
		},
		"start": func(e *engine.MockEngine) { e.StartJobFn = func(context.Context, string) error { return rejected } },
	} {
		t.Run(name, func(t *testing.T) {
			f := newJobFixture(t, job.Limits{})
			breakEngine(f.engine)
			if _, err := f.Start(t.Context(), "env", "user", job.StartRequest{Command: []string{"cmd"}}); !errors.Is(err, job.ErrStart) {
				t.Fatal(err)
			}
			if jobs, _ := f.store.ListJobs(t.Context(), "env"); len(jobs) != 0 {
				t.Fatalf("%v", jobs)
			}
		})
	}
}

// The connection to Docker broke during a start: the job may well be running.
func TestJob_UnconfirmedStartIsKept(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	f.engine.StartJobFn = func(context.Context, string) error { return errors.New("connection reset") }
	if j := f.start(t); j.State != job.Running {
		t.Fatalf("%+v", j)
	}
}

func TestJob_InterruptedStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newJobFixture(t, job.Limits{})
		// The server died before it recorded an exec ID, so nothing can run.
		if err := f.store.CreateJob(t.Context(), &job.Job{ID: "job", EnvironmentID: "env", CreatedAt: time.Now(), Result: job.Result{State: job.Starting}}); err != nil {
			t.Fatal(err)
		}
		if j, err := f.Get(t.Context(), "env", "user", "job"); err != nil || j.State != job.Starting {
			t.Fatalf("%+v %v", j, err)
		}
		time.Sleep(job.StartWindow + time.Second)
		if j, err := f.Get(t.Context(), "env", "user", "job"); err != nil || j.State != job.Failed || j.Error == "" {
			t.Fatalf("%+v %v", j, err)
		}
	})
}

func TestJob_DamagedStatusIsNotARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newJobFixture(t, job.Limits{})
		j := f.start(t)
		f.mu.Lock()
		f.results[j.ID] = job.Result{State: job.Starting} // alive, status unreadable
		f.mu.Unlock()
		time.Sleep(job.StatusWindow + time.Second)
		if got, err := f.Get(t.Context(), "env", "user", j.ID); err != nil || got.State != job.Running {
			t.Fatalf("%+v %v", got, err)
		}
	})
}

func TestJob_LimitsAndPruning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newJobFixture(t, job.Limits{MaxConcurrent: 2, Retention: 1})
		var ids []string
		var mu sync.Mutex
		var starts sync.WaitGroup
		limited := 0
		for range 5 { // concurrent starts must not exceed the limit
			starts.Go(func() {
				j, err := f.Start(t.Context(), "env", "user", job.StartRequest{Command: []string{"cmd"}})
				mu.Lock()
				defer mu.Unlock()
				if errors.Is(err, job.ErrLimit) {
					limited++
				} else if err != nil {
					t.Error(err)
				} else {
					ids = append(ids, j.ID)
				}
			})
		}
		starts.Wait()
		if len(ids) != 2 || limited != 3 {
			t.Fatalf("started %d, limited %d", len(ids), limited)
		}
		for _, id := range ids {
			f.end(id, job.Exited, 0)
		}
		time.Sleep(time.Second)
		third := f.start(t)
		// One of the two finished jobs goes: both its record and its files.
		pruned := f.specs[len(f.specs)-1].Prune
		jobs, _ := f.store.ListJobs(t.Context(), "env")
		if len(pruned) != 1 || !slices.Contains(ids, pruned[0]) || len(jobs) != 2 || jobs[0].ID != third.ID || jobs[1].ID == pruned[0] {
			t.Fatalf("pruned %v, kept %v", pruned, jobs)
		}
		if f.StartLocks() != 0 {
			t.Fatal("locks leaked")
		}
	})
}

func TestJob_ScopeAndEnvironmentState(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	j := f.start(t)
	ctx := t.Context()
	for name, call := range map[string]func(user string) error{
		"start": func(u string) error {
			_, err := f.Start(ctx, "env", u, job.StartRequest{Command: []string{"c"}})
			return err
		},
		"list":   func(u string) error { _, err := f.List(ctx, "env", u); return err },
		"get":    func(u string) error { _, err := f.Get(ctx, "env", u, j.ID); return err },
		"cancel": func(u string) error { _, err := f.Cancel(ctx, "env", u, j.ID); return err },
		"logs":   func(u string) error { _, err := f.Logs(ctx, "env", u, j.ID, "stdout", 0, 10); return err },
	} {
		if err := call("stranger"); !errors.Is(err, environment.ErrNotFound) {
			t.Errorf("%s by another user: %v", name, err)
		}
	}
	env, _ := f.store.Get(ctx, "env", "user")
	release := f.store.ClaimExpiry(env)
	if _, err := f.Start(ctx, "env", "user", job.StartRequest{Command: []string{"c"}}); !errors.Is(err, environment.ErrNotRunning) {
		t.Fatalf("start during reaping: %v", err)
	}
	release()
	// Destroyed between the first check and the record.
	f.engine.InspectJobFn = func(context.Context, string, string, string) (job.Observation, error) {
		_ = f.store.Delete(ctx, "env", "user")
		return job.Observation{Result: job.Result{State: job.Running}}, nil
	}
	before := len(f.specs)
	if _, err := f.Start(ctx, "env", "user", job.StartRequest{Command: []string{"c"}}); !errors.Is(err, environment.ErrNotRunning) || len(f.specs) != before {
		t.Fatalf("start during destroy: %v", err)
	}
}

func TestJob_ContainerTimesAreClamped(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	j := f.start(t)
	past, future, code := time.Unix(0, 0), time.Now().Add(1000*time.Hour), 0
	f.mu.Lock()
	f.results[j.ID] = job.Result{State: job.Exited, ExitCode: &code, StartedAt: &past, FinishedAt: &future}
	f.mu.Unlock()
	got, err := f.Get(t.Context(), "env", "user", j.ID)
	if err != nil || got.StartedAt.Before(j.CreatedAt) || got.FinishedAt.After(time.Now()) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestJob_Validation(t *testing.T) {
	f := newJobFixture(t, job.Limits{})
	for name, req := range map[string]job.StartRequest{
		"no command":    {},
		"empty command": {Command: []string{""}},
		"NUL":           {Command: []string{"a\x00b"}},
		"too large":     {Command: []string{string(make([]byte, 0)), string(slices.Repeat([]byte{'a'}, 65<<10))}},
		"timeout":       {Command: []string{"a"}, TimeoutSeconds: -1},
		"huge timeout":  {Command: []string{"a"}, TimeoutSeconds: 1 << 40},
		"dir":           {Command: []string{"a"}, WorkingDir: "/\x00"},
	} {
		if _, err := f.Start(t.Context(), "env", "user", req); !errors.Is(err, job.ErrInvalid) && !errors.Is(err, job.ErrCommandRequired) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.specs) != 0 {
		t.Fatal("invalid request reached the engine")
	}
}

func TestJobLogPage(t *testing.T) {
	chunk := func(offset, end int64, data string) job.LogChunk {
		return job.LogChunk{Offset: offset, End: end, Data: []byte(data)}
	}
	for _, tc := range []struct {
		name     string
		chunk    job.LogChunk
		offset   int64
		final    bool
		data     string
		encoding string
		next     int64
		skipped  int64
		eof      bool
	}{
		{"running", chunk(0, 2, "ab"), 0, false, "ab", "utf-8", 2, 0, false},
		{"finished", chunk(0, 2, "ab"), 0, true, "ab", "utf-8", 2, 0, true},
		{"finished, more to read", chunk(0, 9, "ab"), 0, true, "ab", "utf-8", 2, 0, false},
		{"finished, rest unreadable", chunk(5, 9, ""), 5, true, "", "utf-8", 5, 0, true},
		{"rotated", chunk(100, 200, "ab"), 30, false, "ab", "utf-8", 102, 70, false},
		{"split character waits", chunk(0, 9, "a\xe2\x82"), 0, false, "a", "utf-8", 1, 0, false},
		{"only a split character", chunk(0, 2, "\xe2\x82"), 0, false, "", "utf-8", 0, 0, false},
		{"split character at the end", chunk(0, 3, "a\xe2\x82"), 0, true, "YeKC", "base64", 3, 0, true},
		{"whole character", chunk(0, 4, "a€"), 0, false, "a€", "utf-8", 4, 0, false},
		{"binary", chunk(0, 3, "\xff\x00a"), 0, false, "/wBh", "base64", 3, 0, false},
	} {
		got := job.Page(tc.chunk, "stdout", tc.offset, tc.final)
		if got.Data != tc.data || got.Encoding != tc.encoding || got.NextOffset != tc.next || got.SkippedBytes != tc.skipped || got.EOF != tc.eof {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}
