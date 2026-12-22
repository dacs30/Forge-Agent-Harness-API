package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace/noop"

	"haas/internal/adapters/storage/memory"
	"haas/internal/environment"
	"haas/internal/platform/telemetry"
	"haas/internal/testkit"
)

func TestReaperRechecksActiveAndCompletedCandidates(t *testing.T) {
	ctx := t.Context()
	s := memory.New(time.Minute, time.Hour)
	env := &environment.Environment{ID: "active", UserID: "user", ContainerID: "live", Status: environment.StatusRunning, LastUsedAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.Create(ctx, env); err != nil {
		t.Fatal(err)
	}
	stops := 0
	r := NewReaper(s, &testkit.Runtime{StopContainerFn: func(context.Context, string) error { stops++; return nil }}, slog.Default(), time.Minute, time.Hour)
	release := s.BeginCommand(env.ID)
	if r.reapOne(ctx, env) {
		t.Fatal("active command reaped")
	}
	if err := s.Touch(ctx, env.ID, env.UserID); err != nil {
		t.Fatal(err)
	}
	release()
	if r.reapOne(ctx, env) || stops != 0 {
		t.Fatal("stale candidate reaped")
	}
	env.ExpiresAt = time.Now().Add(-time.Minute)
	if err := s.Update(ctx, env); err != nil {
		t.Fatal(err)
	}
	release = s.BeginCommand(env.ID)
	defer release()
	r.reap()
	if stops != 1 {
		t.Fatal("max lifetime did not remove active container")
	}
}

func TestReaper_RetriesFailedRemoval(t *testing.T) {
	ctx := t.Context()
	s := memory.New(time.Hour, time.Hour)
	env := &environment.Environment{ID: "expired", UserID: "user", ContainerID: "container", Status: environment.StatusRunning}
	if err := s.Create(ctx, env); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	e := &testkit.Runtime{StopContainerFn: func(_ context.Context, id string) error {
		attempts++
		if id != env.ContainerID {
			t.Fatalf("unexpected container %q", id)
		}
		if attempts == 1 {
			return errors.New("docker unavailable")
		}
		return nil
	}}
	r := NewReaper(s, e, slog.Default(), time.Hour, time.Hour)
	reader := sdkmetric.NewManualReader()
	obs, err := telemetry.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), noop.NewTracerProvider(), s.CountRunning)
	if err != nil {
		t.Fatal(err)
	}
	r.WithTelemetry(obs)
	r.reap()
	if got, err := s.Get(ctx, env.ID, env.UserID); err != nil || got.Status != environment.StatusRunning {
		t.Fatalf("record changed after failed removal: %+v %v", got, err)
	}
	r.reap()
	if _, err := s.Get(ctx, env.ID, env.UserID); err != environment.ErrNotFound || attempts != 2 {
		t.Fatalf("expected successful retry, got %d attempts, lookup error %v", attempts, err)
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "haas.cleanup.failures" && m.Data.(metricdata.Sum[int64]).DataPoints[0].Value == 1 {
				return
			}
		}
	}
	t.Fatalf("want one cleanup failure, got %v", data)
}

func TestReaper_ReapsExpiredEnvironments(t *testing.T) {
	s := memory.New(1*time.Millisecond, 1*time.Millisecond)
	stoppedContainers := make([]string, 0)
	e := &testkit.Runtime{
		StopContainerFn: func(ctx context.Context, containerID string) error {
			stoppedContainers = append(stoppedContainers, containerID)
			return nil
		},
	}
	l := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	// Add an expired environment
	env := &environment.Environment{
		ID:          "env_expired",
		Status:      environment.StatusRunning,
		ContainerID: "container_expired",
		CreatedAt:   time.Now().Add(-2 * time.Hour),
		LastUsedAt:  time.Now().Add(-2 * time.Hour),
		ExpiresAt:   time.Now().Add(-1 * time.Hour),
	}
	s.Create(context.Background(), env)

	r := NewReaper(s, e, l, 1*time.Millisecond, 1*time.Millisecond)
	r.reap()

	if len(stoppedContainers) != 1 {
		t.Fatalf("expected 1 stopped container, got %d", len(stoppedContainers))
	}
	if stoppedContainers[0] != "container_expired" {
		t.Fatalf("expected container_expired, got %s", stoppedContainers[0])
	}

	// Verify env was deleted from store
	_, err := s.Get(context.Background(), "env_expired", "")
	if err != environment.ErrNotFound {
		t.Fatalf("expected env to be deleted from store")
	}
}
