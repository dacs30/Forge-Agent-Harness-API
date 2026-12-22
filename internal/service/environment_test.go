package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/config"
	"haas/internal/skill"
	"haas/internal/snapshot"
	"haas/internal/store"
	"haas/internal/testkit"
)

func testConfig() *config.Config {
	return &config.Config{
		DefaultCPU:           1,
		DefaultMemoryMB:      512,
		DefaultDiskMB:        1024,
		DefaultNetworkPolicy: string(environment.NetworkNone),
		MaxLifetime:          60 * time.Minute,
	}
}

func TestEnvironmentService_CreateEnvironment_RollsBackStoreOnCreateContainerFailure(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	svc := NewEnvironmentService(mem, &engine.MockEngine{
		CreateContainerFn: func(context.Context, *environment.Environment) (string, error) {
			return "", errors.New("boom")
		},
	}, testkit.Logger(), testConfig())

	_, err := svc.CreateEnvironment(ctx, "tenant", "user", CreateEnvironmentInput{Image: "alpine:latest"})
	if !errors.Is(err, ErrCreateContainer) {
		t.Fatalf("expected ErrCreateContainer, got %v", err)
	}

	envs, err := mem.List(ctx, "user")
	if err != nil {
		t.Fatalf("list environments: %v", err)
	}
	if len(envs) != 0 {
		t.Fatalf("expected rollback to remove environment, got %d records", len(envs))
	}
}

func TestEnvironmentService_FailedRemovalSchedulesRetry(t *testing.T) {
	for _, operation := range []string{"destroy", "startup rollback"} {
		t.Run(operation, func(t *testing.T) {
			ctx := t.Context()
			mem := memory.New(time.Hour, time.Hour)
			mock := &engine.MockEngine{
				StopContainerFn: func(context.Context, string) error { return errors.New("docker unavailable") },
			}
			if operation == "startup rollback" {
				mock.StartContainerFn = func(context.Context, string) error { return errors.New("start failed") }
			}
			svc := NewEnvironmentService(mem, mock, testkit.Logger(), testConfig())
			env, err := svc.CreateEnvironment(ctx, "tenant", "user", CreateEnvironmentInput{Image: "alpine"})
			if operation == "destroy" {
				if err != nil {
					t.Fatal(err)
				}
				if err := svc.DestroyEnvironment(ctx, env.ID, "user"); !errors.Is(err, ErrDeleteEnvironment) {
					t.Fatalf("expected delete failure, got %v", err)
				}
			} else if !errors.Is(err, ErrStartContainer) {
				t.Fatalf("expected start failure, got %v", err)
			}
			pending, err := mem.ListExpired(ctx)
			if err != nil || len(pending) != 1 {
				t.Fatalf("expected one pending retry, got %v, %v", pending, err)
			}
			if pending[0].Status != environment.StatusStopping || pending[0].ContainerID != "mock-container-id" {
				t.Fatalf("unexpected pending environment: %+v", pending[0])
			}
		})
	}
}

func TestEnvironmentService_CreateEnvironment_SnapshotRestoreSkipsAllowlist(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	if err := mem.CreateSnapshot(ctx, &snapshot.Snapshot{
		ID:        "snap_test123",
		TenantID:  "tenant",
		UserID:    "user",
		ImageID:   "image-test123",
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}

	cfg := testConfig()
	cfg.AllowedImages = []string{"ubuntu:22.04"}
	var capturedImage string
	svc := NewEnvironmentService(mem, &engine.MockEngine{
		CreateContainerFn: func(_ context.Context, env *environment.Environment) (string, error) {
			capturedImage = env.Spec.Image
			return "container-test123", nil
		},
	}, testkit.Logger(), cfg)

	env, err := svc.CreateEnvironment(ctx, "tenant", "user", CreateEnvironmentInput{SnapshotID: "snap_test123"})
	if err != nil {
		t.Fatalf("create from snapshot: %v", err)
	}
	if capturedImage != "haas-snapshots:snap_test123" {
		t.Fatalf("captured image: want snapshot ref, got %q", capturedImage)
	}
	if env.Spec.Image != capturedImage {
		t.Fatalf("response image: want %q, got %q", capturedImage, env.Spec.Image)
	}
}

func TestEnvironmentService_CreateEnvironment_RunningUpdateFailureIsBestEffort(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	svc := NewEnvironmentService(&updateFailStore{Store: mem}, &engine.MockEngine{}, testkit.Logger(), testConfig())

	env, err := svc.CreateEnvironment(ctx, "tenant", "user", CreateEnvironmentInput{Image: "alpine:latest"})
	if err != nil {
		t.Fatalf("create environment should succeed despite update failure: %v", err)
	}
	if env.Status != environment.StatusRunning {
		t.Fatalf("expected returned environment to be running, got %s", env.Status)
	}
}

func TestEnvironmentService_CreateEnvironment_InjectsRegisteredSkills(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)

	// Register two skills for the user via the skill service.
	cfg := testConfig()
	cfg.SkillsDir = "/root/.claude/skills"
	mock := &engine.MockEngine{}
	skillSvc := skill.NewService(environment.NewService(mem, testkit.Logger()), mem, mock, testkit.Logger(), cfg.SkillsDir, 10<<20)
	for _, name := range []string{"alpha", "beta"} {
		archive := testkit.SkillArchive(t, map[string]string{"SKILL.md": "x"})
		if _, err := skillSvc.Register(ctx, "tenant", "user", name, bytes.NewReader(archive)); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}

	envSvc := NewEnvironmentService(mem, mock, testkit.Logger(), cfg)
	if _, err := envSvc.CreateEnvironment(ctx, "tenant", "user", CreateEnvironmentInput{Image: "alpine:latest"}); err != nil {
		t.Fatalf("create environment: %v", err)
	}

	if len(mock.ExtractedArchives) != 2 {
		t.Fatalf("expected 2 skills injected, got %d (%v)", len(mock.ExtractedArchives), mock.ExtractedArchives)
	}
	for _, dir := range mock.ExtractedArchives {
		if dir != "/root/.claude/skills/alpha" && dir != "/root/.claude/skills/beta" {
			t.Fatalf("unexpected injected dir %q", dir)
		}
	}
}

func TestEnvironmentService_CreateEnvironment_SkillInjectionFailureIsBestEffort(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)

	cfg := testConfig()
	cfg.SkillsDir = "/root/.claude/skills"
	mock := &engine.MockEngine{
		ExtractArchiveFn: func(context.Context, string, string, io.Reader) error {
			return errors.New("extract boom")
		},
	}
	skillSvc := skill.NewService(environment.NewService(mem, testkit.Logger()), mem, mock, testkit.Logger(), cfg.SkillsDir, 10<<20)
	archive := testkit.SkillArchive(t, map[string]string{"SKILL.md": "x"})
	if _, err := skillSvc.Register(ctx, "tenant", "user", "alpha", bytes.NewReader(archive)); err != nil {
		t.Fatalf("register: %v", err)
	}

	envSvc := NewEnvironmentService(mem, mock, testkit.Logger(), cfg)
	env, err := envSvc.CreateEnvironment(ctx, "tenant", "user", CreateEnvironmentInput{Image: "alpine:latest"})
	if err != nil {
		t.Fatalf("create should succeed despite skill injection failure: %v", err)
	}
	if env.Status != environment.StatusRunning {
		t.Fatalf("expected running, got %s", env.Status)
	}
}

type updateFailStore struct {
	store.Store
}

func (s *updateFailStore) Update(context.Context, *environment.Environment) error {
	return errors.New("update failed")
}
