package service

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/store"
	"haas/internal/testkit"
)

func TestExecService_PrepareExec_NotFound(t *testing.T) {
	svc := NewExecService(memory.New(10*time.Minute, 60*time.Minute), &engine.MockEngine{}, testkit.Logger())

	_, err := svc.PrepareExec(context.Background(), "env_missing", "user")
	if !errors.Is(err, environment.ErrNotFound) {
		t.Fatalf("expected environment.ErrNotFound, got %v", err)
	}
}

func TestExecService_StartExec_CommandRequired(t *testing.T) {
	target := &ExecTarget{env: &environment.Environment{ID: "env_test"}}
	svc := NewExecService(memory.New(10*time.Minute, 60*time.Minute), &engine.MockEngine{}, testkit.Logger())

	_, err := svc.StartExec(context.Background(), context.Background(), target, domain.ExecRequest{})
	if !errors.Is(err, ErrCommandRequired) {
		t.Fatalf("expected ErrCommandRequired, got %v", err)
	}
}

type touchFailStore struct{ store.Store }

func (*touchFailStore) Touch(context.Context, string, string) error {
	return errors.New("touch failed")
}

func TestExecService_StartExec_LastUsedUpdateFailureIsBestEffort(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")
	svc := NewExecService(&touchFailStore{Store: mem}, &engine.MockEngine{
		ExecFn: func(context.Context, string, domain.ExecRequest) (io.ReadCloser, error) {
			return io.NopCloser(emptyReader{}), nil
		},
	}, testkit.Logger())

	target, err := svc.PrepareExec(ctx, "env_test", "user")
	if err != nil {
		t.Fatalf("prepare exec: %v", err)
	}
	session, err := svc.StartExec(ctx, ctx, target, domain.ExecRequest{Command: []string{"echo", "hi"}})
	if err != nil {
		t.Fatalf("start exec should succeed despite update failure: %v", err)
	}
	defer session.Reader.Close()
}

func TestExecService_ExitCode(t *testing.T) {
	svc := NewExecService(memory.New(10*time.Minute, 60*time.Minute), &engine.MockEngine{
		ExecExitCodeFn: func(_ context.Context, execID string) (int, error) {
			if execID != "exec-test" {
				t.Fatalf("execID: want exec-test, got %q", execID)
			}
			return 42, nil
		},
	}, testkit.Logger())

	code, ok := svc.ExitCode(context.Background(), &ExecSession{execID: "exec-test", hasExecID: true})
	if !ok {
		t.Fatal("expected exit code to be available")
	}
	if code != 42 {
		t.Fatalf("exit code: want 42, got %d", code)
	}
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) {
	return 0, io.EOF
}
