package storage_test

import (
	"testing"
	"time"

	"haas/internal/adapters/storage"
	"haas/internal/adapters/storage/memory"
	"haas/internal/environment"
)

func TestConcurrentCommands(t *testing.T) {
	for _, s := range []storage.Store{newSQLStore(t), memory.New(time.Minute, time.Hour)} {
		ctx := t.Context()
		env := &environment.Environment{ID: "env", Status: environment.StatusRunning, LastUsedAt: time.Now().Add(-time.Hour), ExpiresAt: time.Now().Add(time.Hour)}
		if err := s.Create(ctx, env); err != nil {
			t.Fatal(err)
		}
		first, second := s.BeginCommand(env.ID), s.BeginCommand(env.ID)
		first()
		if rows, err := s.ListExpired(ctx); err != nil || len(rows) != 0 {
			t.Fatalf("%T: active command expired: %v", s, err)
		}
		if s.ClaimExpiry(env) != nil {
			t.Fatal("claimed stale idle candidate")
		}
		env.ExpiresAt = time.Now().Add(-time.Minute)
		if err := s.Update(ctx, env); err != nil {
			t.Fatal(err)
		}
		if rows, err := s.ListExpired(ctx); err != nil || len(rows) != 1 {
			t.Fatalf("%T: lifetime ignored: %v", s, err)
		}
		release := s.ClaimExpiry(env)
		if release == nil || s.BeginCommand(env.ID) != nil {
			t.Fatal("expiry claim failed")
		}
		release()
		second()
	}
}
