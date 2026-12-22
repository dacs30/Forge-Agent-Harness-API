package sqlstore

import (
	"context"
	"database/sql"
	"time"

	"haas/internal/snapshot"
)

func (s *Store) CreateSnapshot(ctx context.Context, snap *snapshot.Snapshot) error {
	q := s.rebind(`
		INSERT INTO snapshots (id, user_id, tenant_id, environment_id, image_id, label, size, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	_, err := s.db.ExecContext(ctx, q,
		snap.ID, snap.UserID, snap.TenantID, snap.EnvironmentID, snap.ImageID, snap.Label, snap.Size, snap.CreatedAt.Unix(),
	)
	return err
}

func (s *Store) GetSnapshot(ctx context.Context, id, userID string) (*snapshot.Snapshot, error) {
	var q string
	var args []any
	if userID == "" {
		q = s.rebind(`SELECT id, user_id, tenant_id, environment_id, image_id, label, size, created_at FROM snapshots WHERE id = ?`)
		args = []any{id}
	} else {
		q = s.rebind(`SELECT id, user_id, tenant_id, environment_id, image_id, label, size, created_at FROM snapshots WHERE id = ? AND user_id = ?`)
		args = []any{id, userID}
	}
	row := s.db.QueryRowContext(ctx, q, args...)
	snap, err := scanSnapshot(row)
	if err == sql.ErrNoRows {
		return nil, snapshot.ErrNotFound
	}
	return snap, err
}

func (s *Store) ListSnapshots(ctx context.Context, userID string) ([]*snapshot.Snapshot, error) {
	var q string
	var args []any
	base := `SELECT id, user_id, tenant_id, environment_id, image_id, label, size, created_at FROM snapshots`
	if userID == "" {
		q = base
	} else {
		q = s.rebind(base + ` WHERE user_id = ?`)
		args = []any{userID}
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var snaps []*snapshot.Snapshot
	for rows.Next() {
		snap, err := scanSnapshot(rows)
		if err != nil {
			return nil, err
		}
		snaps = append(snaps, snap)
	}
	return snaps, rows.Err()
}

// ListSnapshotsByTenant returns all snapshots for a tenant across all end-users.
func (s *Store) ListSnapshotsByTenant(ctx context.Context, tenantID string) ([]*snapshot.Snapshot, error) {
	q := s.rebind(`SELECT id, user_id, tenant_id, environment_id, image_id, label, size, created_at FROM snapshots WHERE tenant_id = ?`)
	rows, err := s.db.QueryContext(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var snaps []*snapshot.Snapshot
	for rows.Next() {
		snap, err := scanSnapshot(rows)
		if err != nil {
			return nil, err
		}
		snaps = append(snaps, snap)
	}
	return snaps, rows.Err()
}

func (s *Store) DeleteSnapshot(ctx context.Context, id, userID string) error {
	var q string
	var args []any
	if userID == "" {
		q = s.rebind(`DELETE FROM snapshots WHERE id = ?`)
		args = []any{id}
	} else {
		q = s.rebind(`DELETE FROM snapshots WHERE id = ? AND user_id = ?`)
		args = []any{id, userID}
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return snapshot.ErrNotFound
	}
	return nil
}

func scanSnapshot(row scanner) (*snapshot.Snapshot, error) {
	var snap snapshot.Snapshot
	var createdAt int64
	err := row.Scan(&snap.ID, &snap.UserID, &snap.TenantID, &snap.EnvironmentID, &snap.ImageID, &snap.Label, &snap.Size, &createdAt)
	if err != nil {
		return nil, err
	}
	snap.CreatedAt = time.Unix(createdAt, 0).UTC()
	return &snap, nil
}
