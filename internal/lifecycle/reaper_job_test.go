package lifecycle

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/config"
	"haas/internal/service"
)

func TestReaperKeepsEnvironmentsWithUnfinishedJobs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		s := memory.New(10*time.Minute, 3*time.Hour)
		stops := 0
		e := &engine.MockEngine{StopContainerFn: func(context.Context, string) error { stops++; return nil }}
		seed := func() {
			now := time.Now()
			if err := s.Create(ctx, &environment.Environment{ID: "env", UserID: "user", ContainerID: "c", Status: environment.StatusRunning, LastUsedAt: now, ExpiresAt: now.Add(3 * time.Hour)}); err != nil {
				t.Fatal(err)
			}
			// Only the stored record exists, as after a server restart.
			if err := s.CreateJob(ctx, &domain.Job{ID: "job", EnvironmentID: "env", ExecID: "exec", CreatedAt: now, JobResult: domain.JobResult{State: domain.JobStarting}}); err != nil {
				t.Fatal(err)
			}
		}
		r := NewReaper(s, e, slog.Default(), 10*time.Minute, 3*time.Hour).WithJobs(service.NewJobService(s, e, nil, &config.Config{}))
		sweep := func(d time.Duration) {
			for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(30 * time.Second) {
				r.reap()
			}
		}
		seed()
		sweep(time.Hour)
		if stops != 0 {
			t.Fatal("reaped while a job was running")
		}
		e.InspectJobFn = func(context.Context, string, string, string) (engine.JobObservation, error) {
			return engine.JobObservation{}, errors.New("docker down")
		}
		sweep(20 * time.Minute)
		if stops != 0 {
			t.Fatal("reaped while the job state was unknown")
		}
		code := 0
		e.InspectJobFn = func(context.Context, string, string, string) (engine.JobObservation, error) {
			return engine.JobObservation{JobResult: domain.JobResult{State: domain.JobExited, ExitCode: &code}}, nil
		}
		r.reap()
		sweep(9 * time.Minute)
		if stops != 0 {
			t.Fatal("no idle period after the job finished")
		}
		sweep(3 * time.Minute)
		if stops != 1 {
			t.Fatal("idle environment kept after its job finished")
		}

		// Maximum lifetime applies whatever the job does.
		e.InspectJobFn = nil
		seed()
		sweep(3*time.Hour - time.Minute)
		if stops != 1 {
			t.Fatal("reaped early")
		}
		sweep(2 * time.Minute)
		if jobs, _ := s.ListJobs(ctx, "env"); stops != 2 || len(jobs) != 0 {
			t.Fatalf("maximum lifetime not applied: %d stops, jobs %v", stops, jobs)
		}
	})
}
