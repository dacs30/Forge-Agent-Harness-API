package storage_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/adapters/storage/sqlstore"
	"haas/internal/domain"
	"haas/internal/environment"
	"haas/internal/store"
)

func jobStores(t *testing.T) map[string]store.Store {
	return map[string]store.Store{"memory": memory.New(time.Minute, time.Hour), "sqlite": newSQLStore(t)}
}

func jobEnv(t *testing.T, s store.Store, id string, status environment.Status) {
	t.Helper()
	now := time.Now()
	if err := s.Create(t.Context(), &environment.Environment{ID: id, UserID: "user", Status: status, CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

func newJob(id, env string, at time.Time) *domain.Job {
	return &domain.Job{ID: id, EnvironmentID: env, Command: []string{"echo", "a b", "é"}, WorkingDir: "/w", TimeoutSeconds: 5, CreatedAt: at, JobResult: domain.JobResult{State: domain.JobStarting}}
}

func TestStore_JobLifecycle(t *testing.T) {
	for name, s := range jobStores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			jobEnv(t, s, "env", environment.StatusRunning)
			jobEnv(t, s, "other", environment.StatusRunning)
			jobEnv(t, s, "stopping", environment.StatusStopping)
			at := time.UnixMilli(1_700_000_000_123)
			for _, env := range []string{"missing", "stopping"} {
				if err := s.CreateJob(ctx, newJob("x", env, at)); !errors.Is(err, environment.ErrNotFound) {
					t.Fatalf("job in %s environment: %v", env, err)
				}
			}
			for i, id := range []string{"a", "b"} {
				if err := s.CreateJob(ctx, newJob(id, "env", at.Add(time.Duration(i)*time.Millisecond))); err != nil {
					t.Fatal(err)
				}
			}
			must := func(want bool) func(bool, error) {
				return func(ok bool, err error) {
					t.Helper()
					if err != nil || ok != want {
						t.Fatalf("updated=%v, want %v: %v", ok, want, err)
					}
				}
			}
			must(true)(s.SetJobExec(ctx, "env", "a", "exec"))
			must(true)(s.RequestJobCancel(ctx, "env", "a", at.Add(time.Second)))
			must(true)(s.RequestJobCancel(ctx, "env", "a", at.Add(time.Minute)))
			must(false)(s.SetJobExec(ctx, "other", "a", "wrong environment"))
			job, err := s.GetJob(ctx, "env", "a")
			if err != nil || job.ExecID != "exec" || job.Command[2] != "é" || job.WorkingDir != "/w" || job.TimeoutSeconds != 5 ||
				!job.CreatedAt.Equal(at) || !job.CancelRequestedAt.Equal(at.Add(time.Second)) || job.ExitCode != nil || job.StartedAt != nil {
				t.Fatalf("%+v %v", job, err)
			}
			if _, err := s.GetJob(ctx, "other", "a"); !errors.Is(err, store.ErrJobNotFound) {
				t.Fatalf("job visible through another environment: %v", err)
			}

			code, end := 0, at.Add(time.Minute)
			must(true)(s.FinishJob(ctx, "env", "a", domain.JobResult{State: domain.JobExited, ExitCode: &code, StartedAt: &at, FinishedAt: &end, StdoutBytes: 9}))
			// Terminal states never change.
			must(false)(s.FinishJob(ctx, "env", "a", domain.JobResult{State: domain.JobLost}))
			must(false)(s.RequestJobCancel(ctx, "env", "a", at))
			must(false)(s.SetJobExec(ctx, "env", "a", "late"))
			job, err = s.GetJob(ctx, "env", "a")
			if err != nil || job.State != domain.JobExited || job.ExitCode == nil || *job.ExitCode != 0 || !job.FinishedAt.Equal(end) || job.StdoutBytes != 9 || job.ExecID != "exec" {
				t.Fatalf("%+v %v", job, err)
			}
			jobs, err := s.ListJobs(ctx, "env")
			if err != nil || len(jobs) != 2 || jobs[0].ID != "b" {
				t.Fatalf("list %v %v", jobs, err)
			}
			if err := s.DeleteJobs(ctx, "other", []string{"b"}); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteJobs(ctx, "env", []string{"a"}); err != nil {
				t.Fatal(err)
			}
			if jobs, _ := s.ListJobs(ctx, "env"); len(jobs) != 1 || jobs[0].ID != "b" {
				t.Fatalf("after delete %v", jobs)
			}
			if err := s.Delete(ctx, "env", "user"); err != nil {
				t.Fatal(err)
			}
			if jobs, err := s.ListJobs(ctx, "env"); err != nil || len(jobs) != 0 {
				t.Fatalf("jobs outlived their environment: %v %v", jobs, err)
			}
		})
	}
}

// A database created before jobs existed gains the table and keeps its rows.
func TestSQLStore_JobsMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	open := func() (*sql.DB, *sqlstore.Store) {
		t.Helper()
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		s, err := sqlstore.New(db, "sqlite", time.Minute, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return db, s
	}
	db, s := open()
	jobEnv(t, s, "env", environment.StatusRunning)
	if _, err := db.Exec(`DROP TABLE jobs`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	db, s = open()
	if err := s.CreateJob(t.Context(), newJob("job", "env", time.Now())); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	db, s = open() // migrating again is harmless
	defer func() { _ = db.Close() }()
	if job, err := s.GetJob(t.Context(), "env", "job"); err != nil || job.State != domain.JobStarting {
		t.Fatalf("%+v %v", job, err)
	}
}
