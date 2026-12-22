package memory

import (
	"sync"
	"time"

	"haas/internal/domain"
	"haas/internal/store"
)

type Store struct {
	store.Activity
	mu          sync.RWMutex
	envs        map[string]*domain.Environment
	snapshots   map[string]*domain.Snapshot
	skills      map[string]*skillRecord
	jobs        map[string]map[string]*domain.Job // by environment, then job
	idleTimeout time.Duration
	maxLifetime time.Duration
}

// skillRecord bundles skill metadata with its archive bytes for the in-memory store.
type skillRecord struct {
	skill   *domain.Skill
	archive []byte
}

func New(idleTimeout, maxLifetime time.Duration) *Store {
	return &Store{
		envs:        make(map[string]*domain.Environment),
		snapshots:   make(map[string]*domain.Snapshot),
		skills:      make(map[string]*skillRecord),
		jobs:        make(map[string]map[string]*domain.Job),
		idleTimeout: idleTimeout,
		maxLifetime: maxLifetime,
	}
}
