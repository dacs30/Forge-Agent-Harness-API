// Package store is the union of the repositories, implemented by the memory and
// SQL stores.
package store

import (
	"context"

	"haas/internal/environment"
	"haas/internal/job"
	"haas/internal/skill"
	"haas/internal/snapshot"
)

type Store interface {
	environment.Repository
	snapshot.Repository
	skill.Repository
	job.Repository

	// BootstrapUser persists a key-hash → user-ID mapping on startup.
	// Called once per API key when using a persistent store.
	// No-op for the in-memory store.
	BootstrapUser(ctx context.Context, keyHash, userID string) error
}
