package execution_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/execution"
	"haas/internal/store"
	"haas/internal/testkit"
)

// recorder is an execution.Output that keeps everything as text.
type recorder struct{ events []string }

func (r *recorder) Started() { r.events = append(r.events, "started") }
func (r *recorder) Write(stream string, data []byte) error {
	r.events = append(r.events, stream+":"+string(data))
	return nil
}
func (r *recorder) Exited(code int) error {
	r.events = append(r.events, "exit:"+string(rune('0'+code)))
	return nil
}

func run(t *testing.T, s store.Store, e *engine.MockEngine, req execution.Request) ([]string, error) {
	t.Helper()
	envs := environment.NewService(s, testkit.Logger())
	env, err := envs.Running(t.Context(), "env_test", "user")
	if err != nil {
		t.Fatal(err)
	}
	out := &recorder{}
	err = execution.NewService(envs, e, testkit.Logger()).Run(t.Context(), env, req, out)
	return out.events, err
}

func runningStore(t *testing.T) *memory.Store {
	t.Helper()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")
	return mem
}

func TestRun_CommandRequired(t *testing.T) {
	events, err := run(t, runningStore(t), &engine.MockEngine{}, execution.Request{})
	if !errors.Is(err, execution.ErrCommandRequired) || len(events) != 0 {
		t.Fatalf("got %v and output %v", err, events)
	}
}

type touchFailStore struct{ store.Store }

func (*touchFailStore) Touch(context.Context, string, string) error {
	return errors.New("touch failed")
}

func TestRun_LastUsedUpdateFailureIsBestEffort(t *testing.T) {
	if _, err := run(t, &touchFailStore{Store: runningStore(t)}, &engine.MockEngine{}, execution.Request{Command: []string{"echo", "hi"}}); err != nil {
		t.Fatalf("command should succeed despite update failure: %v", err)
	}
}

func TestRun_ReportsOutputThenExitCode(t *testing.T) {
	mock := &engine.MockEngine{
		ExecFn: func(context.Context, string, execution.Request) (execution.Process, error) {
			return &engine.MockProcess{Stdout: io.NopCloser(strings.NewReader("hi")), ID: "exec-test"}, nil
		},
		ExecExitCodeFn: func(_ context.Context, execID string) (int, error) {
			if execID != "exec-test" {
				t.Fatalf("execID: want exec-test, got %q", execID)
			}
			return 4, nil
		},
	}
	events, err := run(t, runningStore(t), mock, execution.Request{Command: []string{"echo"}})
	if want := []string{"started", "stdout:hi", "exit:4"}; err != nil || !slices.Equal(events, want) {
		t.Fatalf("got %v %v, want %v", events, err, want)
	}
}

func TestRun_NotDuringRemoval(t *testing.T) {
	mem := runningStore(t)
	env, err := mem.Get(t.Context(), "env_test", "user")
	if err != nil {
		t.Fatal(err)
	}
	defer mem.ClaimExpiry(env)()
	events, err := run(t, mem, &engine.MockEngine{}, execution.Request{Command: []string{"echo"}})
	if !errors.Is(err, environment.ErrNotRunning) || len(events) != 0 {
		t.Fatalf("got %v and output %v", err, events)
	}
}
