// Package storage_test checks behaviour that every store must share.
package storage_test

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"haas/internal/adapters/storage"
	"haas/internal/adapters/storage/memory"
	"haas/internal/adapters/storage/sqlstore"
)

var _ = []storage.Store{(*memory.Store)(nil), (*sqlstore.Store)(nil)}

func newSQLStore(t *testing.T) *sqlstore.Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := sqlstore.New(db, "sqlite", 5*time.Minute, 30*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
