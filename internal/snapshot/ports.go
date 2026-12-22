package snapshot

import (
	"context"
	"errors"
)

var ErrNotFound = errors.New("snapshot not found")

type Repository interface {
	CreateSnapshot(ctx context.Context, snap *Snapshot) error
	GetSnapshot(ctx context.Context, id, userID string) (*Snapshot, error)
	ListSnapshots(ctx context.Context, userID string) ([]*Snapshot, error)
	DeleteSnapshot(ctx context.Context, id, userID string) error
	// ListSnapshotsByTenant returns the snapshots of all end-users of a tenant.
	ListSnapshotsByTenant(ctx context.Context, tenantID string) ([]*Snapshot, error)
}

// Runtime saves container filesystems as local images.
type Runtime interface {
	// SnapshotContainer commits the container's filesystem to an image tagged
	// "haas-snapshots:{snapshotID}" and returns the image ID.
	SnapshotContainer(ctx context.Context, containerID, snapshotID string) (imageID string, err error)
	DeleteSnapshotImage(ctx context.Context, imageID string) error
}
