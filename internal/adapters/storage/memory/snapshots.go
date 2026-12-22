package memory

import (
	"context"

	"haas/internal/snapshot"
)

func (s *Store) CreateSnapshot(_ context.Context, snap *snapshot.Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshots[snap.ID] = snap
	return nil
}

func (s *Store) GetSnapshot(_ context.Context, id, userID string) (*snapshot.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	snap, ok := s.snapshots[id]
	if !ok {
		return nil, snapshot.ErrNotFound
	}
	if userID != "" && snap.UserID != userID {
		return nil, snapshot.ErrNotFound
	}
	return snap, nil
}

func (s *Store) ListSnapshots(_ context.Context, userID string) ([]*snapshot.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*snapshot.Snapshot, 0, len(s.snapshots))
	for _, snap := range s.snapshots {
		if userID != "" && snap.UserID != userID {
			continue
		}
		result = append(result, snap)
	}
	return result, nil
}

func (s *Store) DeleteSnapshot(_ context.Context, id, userID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.snapshots[id]
	if !ok {
		return snapshot.ErrNotFound
	}
	if userID != "" && snap.UserID != userID {
		return snapshot.ErrNotFound
	}
	delete(s.snapshots, id)
	return nil
}

// ListSnapshotsByTenant returns all snapshots whose TenantID matches, spanning all end-users.
func (s *Store) ListSnapshotsByTenant(_ context.Context, tenantID string) ([]*snapshot.Snapshot, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*snapshot.Snapshot, 0, len(s.snapshots))
	for _, snap := range s.snapshots {
		if snap.TenantID == tenantID {
			result = append(result, snap)
		}
	}
	return result, nil
}
