package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"haas/internal/adapters/storage/memory"
	"haas/internal/adapters/storage/sqlstore"
	"haas/internal/engine"
	"haas/internal/environment"
)

type inventory struct {
	containers map[string]engine.ContainerInfo
	failure    error
	removed    []string
}

func (i *inventory) Containers(context.Context) ([]engine.ContainerInfo, error) {
	var result []engine.ContainerInfo
	for _, c := range i.containers {
		result = append(result, c)
	}
	return result, nil
}
func (i *inventory) StopContainer(_ context.Context, id string) error {
	if i.failure != nil {
		return i.failure
	}
	i.removed = append(i.removed, id)
	delete(i.containers, id)
	return nil
}
func TestReconcileRestart(t *testing.T) {
	ctx := t.Context()
	path := t.TempDir() + "/restart.db"
	open := func() (*sqlstore.Store, *sql.DB) {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		s, err := sqlstore.New(db, "sqlite", time.Hour, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return s, db
	}
	s, db := open()
	expires := time.Now().Add(time.Hour).Truncate(time.Second)
	for _, env := range []environment.Environment{
		{ID: "healthy", UserID: "one", ContainerID: "live", Status: environment.StatusRunning, ExpiresAt: expires},
		{ID: "missing", UserID: "two", ContainerID: "gone", Status: environment.StatusRunning},
		{ID: "partial", Status: environment.StatusCreating},
		{ID: "dead", ContainerID: "exited", Status: environment.StatusRunning},
		{ID: "pending", ContainerID: "retry", Status: environment.StatusStopping},
	} {
		if err := s.Create(ctx, &env); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	i := &inventory{containers: map[string]engine.ContainerInfo{
		"live":   {ID: "live", EnvID: "healthy", Owned: true, State: "running"},
		"half":   {ID: "half", EnvID: "partial", Owned: true, State: "running"},
		"exited": {ID: "exited", EnvID: "dead", Owned: true, State: "exited"},
		"retry":  {ID: "retry", EnvID: "pending", Owned: true, State: "running"},
		"orphan": {ID: "orphan", EnvID: "lost", Owned: true, State: "created"},
		"other":  {ID: "other", EnvID: "partial", State: "running"},
	}}
	for range 2 {
		s, db = open()
		if err := Reconcile(ctx, s, i, true); err != nil {
			t.Fatal(err)
		}
		rows, err := s.List(ctx, "")
		if err != nil || len(rows) != 1 || rows[0].ID != "healthy" || !rows[0].ExpiresAt.Equal(expires) {
			t.Fatalf("rows: %+v %v", rows, err)
		}
		if len(i.removed) != 4 || i.containers["live"].ID == "" || i.containers["other"].ID == "" {
			t.Fatalf("removed %v", i.removed)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
func TestReconcileTransientState(t *testing.T) {
	ctx := t.Context()
	s := memory.New(time.Hour, time.Hour)
	if err := s.Create(ctx, &environment.Environment{ID: "env", ContainerID: "id", Status: environment.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	i := &inventory{containers: map[string]engine.ContainerInfo{"id": {ID: "id", EnvID: "env", Owned: true, State: "restarting"}}}
	if Reconcile(ctx, s, i, true) == nil || len(i.removed) != 0 {
		t.Fatal("transient state must not be treated as dead")
	}
	if _, err := s.Get(ctx, "env", ""); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileFailsClosed(t *testing.T) {
	ctx := t.Context()
	s := memory.New(time.Hour, time.Hour)
	if err := s.Create(ctx, &environment.Environment{ID: "env", ContainerID: "id", Status: environment.StatusStopping}); err != nil {
		t.Fatal(err)
	}
	i := &inventory{containers: map[string]engine.ContainerInfo{"id": {ID: "id", EnvID: "env"}, "orphan": {ID: "orphan", EnvID: "lost", Owned: true}}}
	if Reconcile(ctx, s, i, true) == nil || len(i.removed) != 0 {
		t.Fatal("ownership conflict must stop startup before cleanup")
	}
	i.containers["id"] = engine.ContainerInfo{ID: "id", EnvID: "env", Owned: true, State: "running"}
	i.failure = errors.New("unavailable")
	if !errors.Is(Reconcile(ctx, s, i, false), i.failure) {
		t.Fatal("lost removal failure")
	}
	if _, err := s.Get(ctx, "env", ""); err != nil {
		t.Fatal(err)
	}
	i.failure = nil
	if err := Reconcile(ctx, s, i, false); err != nil || len(i.removed) != 1 || i.removed[0] != "id" {
		t.Fatalf("unexpected cleanup: %v %v", i.removed, err)
	}
}
