package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"haas/internal/adapters/storage/memory"
	"haas/internal/adapters/storage/sqlstore"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/config"
	"haas/internal/snapshot"
	"haas/internal/store"
	"haas/internal/testkit"
)

func quotaStores(t *testing.T, test func(*testing.T, store.Store)) {
	t.Helper()
	t.Run("memory", func(t *testing.T) { test(t, memory.New(time.Hour, time.Hour)) })
	t.Run("sqlite", func(t *testing.T) {
		db, err := sql.Open("sqlite", t.TempDir()+"/test.db?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		s, err := sqlstore.New(db, "sqlite", time.Hour, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		test(t, s)
	})
}

func quotaConfig(t *testing.T, resource, limit string) *config.Config {
	for _, key := range []string{"ENVIRONMENTS", "CPU", "MEMORY_MB"} {
		t.Setenv("HAAS_TENANT_MAX_"+key, "0")
	}
	t.Setenv("HAAS_TENANT_MAX_"+resource, limit)
	t.Setenv("HAAS_DEFAULT_CPU", "0.1")
	t.Setenv("HAAS_DEFAULT_MEMORY_MB", "512")
	t.Setenv("HAAS_ALLOWED_IMAGES", "")
	return config.Load()
}

func TestQuotaConcurrent(t *testing.T) {
	for resource, limit := range map[string]string{"ENVIRONMENTS": "3", "CPU": "0.3", "MEMORY_MB": "1536"} {
		t.Run(resource, func(t *testing.T) {
			quotaStores(t, func(t *testing.T, s store.Store) {
				cfg := quotaConfig(t, resource, limit)
				ctx := t.Context()
				if err := s.CreateSnapshot(ctx, &snapshot.Snapshot{ID: "snap", UserID: "user", TenantID: "a", ImageID: "image"}); err != nil {
					t.Fatal(err)
				}
				var calls atomic.Int32
				mock := &engine.MockEngine{CreateContainerFn: func(_ context.Context, e *environment.Environment) (string, error) { calls.Add(1); return e.ID, nil }}
				start := make(chan struct{})
				results := make(chan error, 16)
				for i := range cap(results) {
					go func() {
						svc := NewEnvironmentService(s, mock, testkit.Logger(), cfg)
						user := fmt.Sprint(i)
						input := CreateEnvironmentInput{Image: "alpine"}
						if i%2 == 0 {
							input = CreateEnvironmentInput{SnapshotID: "snap"}
							user = "user"
						}
						<-start
						_, err := svc.CreateEnvironment(ctx, "a", user, input)
						results <- err
					}()
				}
				close(start)
				admitted := 0
				for range cap(results) {
					err := <-results
					if err == nil {
						admitted++
					} else if !strings.Contains(err.Error(), "quota") || !strings.Contains(err.Error(), strings.ToLower(resource)) {
						t.Errorf("unexpected rejection: %v", err)
					}
				}
				if admitted != 3 || calls.Load() != 3 {
					t.Fatalf("admitted %d; engine calls %d, want 3", admitted, calls.Load())
				}
				if _, err := NewEnvironmentService(s, mock, testkit.Logger(), cfg).CreateEnvironment(ctx, "b", "other", CreateEnvironmentInput{Image: "alpine"}); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestQuotaDuringStartup(t *testing.T) {
	quotaStores(t, func(t *testing.T, s store.Store) {
		ctx := t.Context()
		cfg := quotaConfig(t, "ENVIRONMENTS", "1")
		mock := &engine.MockEngine{}
		svc := NewEnvironmentService(s, mock, testkit.Logger(), cfg)
		mock.CreateContainerFn = func(ctx context.Context, e *environment.Environment) (string, error) {
			if err := svc.DestroyEnvironment(ctx, e.ID, e.UserID); err == nil {
				t.Error("destroy released pending admission")
			}
			return "id", nil
		}
		if _, err := svc.CreateEnvironment(ctx, "a", "user", CreateEnvironmentInput{Image: "alpine"}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestQuotaCanceledRollback(t *testing.T) {
	quotaStores(t, func(t *testing.T, s store.Store) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		mock := &engine.MockEngine{CreateContainerFn: func(context.Context, *environment.Environment) (string, error) { cancel(); return "", context.Canceled }}
		svc := NewEnvironmentService(s, mock, testkit.Logger(), quotaConfig(t, "ENVIRONMENTS", "1"))
		if _, err := svc.CreateEnvironment(ctx, "a", "user", CreateEnvironmentInput{Image: "alpine"}); !errors.Is(err, ErrCreateContainer) {
			t.Fatal(err)
		}
		mock.CreateContainerFn = nil
		if _, err := svc.CreateEnvironment(t.Context(), "a", "user", CreateEnvironmentInput{Image: "alpine"}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestQuotaCleanup(t *testing.T) {
	quotaStores(t, func(t *testing.T, s store.Store) {
		ctx := t.Context()
		mock := &engine.MockEngine{StopContainerFn: func(context.Context, string) error { return errors.New("busy") }}
		svc := NewEnvironmentService(s, mock, testkit.Logger(), quotaConfig(t, "ENVIRONMENTS", "1"))
		create := func() (*CreateEnvironmentResult, error) {
			return svc.CreateEnvironment(ctx, "a", "user", CreateEnvironmentInput{Image: "alpine"})
		}
		e, err := create()
		if err != nil {
			t.Fatal(err)
		}
		if svc.DestroyEnvironment(ctx, e.ID, "user") == nil {
			t.Fatal("expected stop failure")
		}
		if _, err := create(); err == nil || !strings.Contains(err.Error(), "quota") {
			t.Fatalf("pending cleanup: %v", err)
		}
		mock.StopContainerFn = nil
		if err := svc.DestroyEnvironment(ctx, e.ID, "user"); err != nil {
			t.Fatal(err)
		}
		if _, err := create(); err != nil {
			t.Fatal(err)
		}
	})
}
