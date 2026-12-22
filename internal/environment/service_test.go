package environment_test

import (
	"errors"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/environment"
	"haas/internal/testkit"
)

func TestRunning(t *testing.T) {
	mem := memory.New(time.Hour, time.Hour)
	testkit.RunningEnvironment(t, mem, "env", "tenant", "user")
	svc := environment.NewService(mem, testkit.Logger())
	env, err := svc.Running(t.Context(), "env", "user")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{"env_missing", "user"}, {"env", "stranger"}} {
		if _, err := svc.Running(t.Context(), tc[0], tc[1]); !errors.Is(err, environment.ErrNotFound) {
			t.Fatalf("%v: expected ErrNotFound, got %v", tc, err)
		}
	}
	env.Status = environment.StatusStopping
	if err := mem.Update(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Running(t.Context(), "env", "user"); !errors.Is(err, environment.ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
}
