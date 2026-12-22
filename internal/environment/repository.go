package environment

import (
	"context"
	"errors"
)

var (
	// ErrNotFound also covers environments of other users, so that callers
	// cannot learn that they exist.
	ErrNotFound      = errors.New("environment not found")
	ErrQuotaExceeded = errors.New("tenant quota exceeded")
)

// Repository stores environments.
//
// Get, List, and Delete are scoped to a userID. Passing userID="" bypasses the
// ownership filter — reserved for internal use by the reaper and startup
// reconciliation, which must operate across all tenants.
type Repository interface {
	Create(ctx context.Context, env *Environment) error
	// Admit atomically checks aggregate tenant usage and inserts the reservation.
	Admit(ctx context.Context, env *Environment, quota Quota) error
	Get(ctx context.Context, id, userID string) (*Environment, error)
	// Update replaces the whole record. To record use, call Touch instead: a
	// stale copy would overwrite newer changes.
	Update(ctx context.Context, env *Environment) error
	Delete(ctx context.Context, id, userID string) error
	List(ctx context.Context, userID string) ([]*Environment, error)
	// ListByTenant returns the environments of all end-users of a tenant.
	ListByTenant(ctx context.Context, tenantID string) ([]*Environment, error)
	CountRunning(ctx context.Context) (int64, error)

	// ListExpired returns environments past their lifetime, and idle ones
	// without commands in progress.
	ListExpired(ctx context.Context) ([]*Environment, error)
	// Touch records that a running environment was used now.
	Touch(ctx context.Context, id, userID string) error
	// BeginCommand and ClaimExpiry exclude each other; see Activity.
	BeginCommand(id string) func()
	ClaimExpiry(env *Environment) func()
}
