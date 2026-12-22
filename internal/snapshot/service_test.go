package snapshot_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"haas/internal/adapters/storage/memory"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/snapshot"
	"haas/internal/store"
	"haas/internal/testkit"
)

func newService(s store.Store, runtime snapshot.Runtime) *snapshot.Service {
	return snapshot.NewService(environment.NewService(s, testkit.Logger()), s, runtime, testkit.Logger())
}

func TestSnapshotService_CreateSnapshot_CleansUpImageOnStoreFailure(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	testkit.RunningEnvironment(t, mem, "env_test", "tenant", "user")

	var deletedImageID string
	svc := newService(&createSnapshotFailStore{Store: mem}, &engine.MockEngine{
		SnapshotContainerFn: func(context.Context, string, string) (string, error) {
			return "image-test123", nil
		},
		DeleteSnapshotImageFn: func(_ context.Context, imageID string) error {
			deletedImageID = imageID
			return nil
		},
	})

	_, err := svc.Create(ctx, "tenant", "user", "env_test", "label")
	if !errors.Is(err, snapshot.ErrStore) {
		t.Fatalf("expected snapshot.ErrStore, got %v", err)
	}
	if deletedImageID != "image-test123" {
		t.Fatalf("expected cleanup of image-test123, got %q", deletedImageID)
	}
}

func TestSnapshotService_DeleteSnapshot_IgnoresImageDeleteFailure(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	if err := mem.CreateSnapshot(ctx, &snapshot.Snapshot{
		ID:        "snap_test",
		TenantID:  "tenant",
		UserID:    "user",
		ImageID:   "image-test123",
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}

	svc := newService(mem, &engine.MockEngine{
		DeleteSnapshotImageFn: func(context.Context, string) error {
			return errors.New("image already gone")
		},
	})

	if err := svc.Delete(ctx, "snap_test", "user"); err != nil {
		t.Fatalf("delete snapshot should succeed despite image delete failure: %v", err)
	}
	if _, err := mem.GetSnapshot(ctx, "snap_test", "user"); !errors.Is(err, snapshot.ErrNotFound) {
		t.Fatalf("expected snapshot record to be deleted, got %v", err)
	}
}

func TestSnapshotService_CreateSnapshot_RequiresRunningEnvironment(t *testing.T) {
	ctx := context.Background()
	mem := memory.New(10*time.Minute, 60*time.Minute)
	if err := mem.Create(ctx, &environment.Environment{
		ID:         "env_stopped",
		TenantID:   "tenant",
		UserID:     "user",
		Status:     environment.StatusStopped,
		CreatedAt:  time.Now(),
		LastUsedAt: time.Now(),
		ExpiresAt:  time.Now().Add(60 * time.Minute),
	}); err != nil {
		t.Fatalf("seed environment: %v", err)
	}

	svc := newService(mem, &engine.MockEngine{})

	_, err := svc.Create(ctx, "tenant", "user", "env_stopped", "")
	if !errors.Is(err, environment.ErrNotRunning) {
		t.Fatalf("expected environment.ErrNotRunning, got %v", err)
	}
}

type createSnapshotFailStore struct {
	store.Store
}

func (s *createSnapshotFailStore) CreateSnapshot(context.Context, *snapshot.Snapshot) error {
	return errors.New("create snapshot failed")
}
