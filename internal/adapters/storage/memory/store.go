package memory

import (
	"sync"
	"time"

	"haas/internal/environment"
	"haas/internal/job"
	"haas/internal/skill"
	"haas/internal/snapshot"
)

type Store struct {
	environment.Activity
	mu          sync.RWMutex
	envs        map[string]*environment.Environment
	snapshots   map[string]*snapshot.Snapshot
	skills      map[string]*skillRecord
	jobs        map[string]map[string]*job.Job // by environment, then job
	idleTimeout time.Duration
	maxLifetime time.Duration
}

// skillRecord bundles skill metadata with its archive bytes for the in-memory store.
type skillRecord struct {
	skill   *skill.Skill
	archive []byte
}

func New(idleTimeout, maxLifetime time.Duration) *Store {
	return &Store{
		envs:        make(map[string]*environment.Environment),
		snapshots:   make(map[string]*snapshot.Snapshot),
		skills:      make(map[string]*skillRecord),
		jobs:        make(map[string]map[string]*job.Job),
		idleTimeout: idleTimeout,
		maxLifetime: maxLifetime,
	}
}
