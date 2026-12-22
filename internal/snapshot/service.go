package snapshot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"haas/internal/environment"
	"haas/internal/platform/id"
)

var (
	ErrGet    = errors.New("failed to get snapshot")
	ErrCreate = errors.New("failed to create snapshot")
	ErrStore  = errors.New("failed to store snapshot")
	ErrList   = errors.New("failed to list snapshots")
	ErrDelete = errors.New("failed to delete snapshot")
)

type Service struct {
	envs    *environment.Service
	repo    Repository
	runtime Runtime
	logger  *slog.Logger
}

func NewService(envs *environment.Service, repo Repository, runtime Runtime, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{envs: envs, repo: repo, runtime: runtime, logger: logger}
}

func (s *Service) Create(ctx context.Context, tenantID, userID, envID, label string) (*Snapshot, error) {
	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return nil, err
	}

	snapID := id.New("snap", 12)

	imageID, err := s.runtime.SnapshotContainer(ctx, env.ContainerID, snapID)
	if err != nil {
		s.logger.Error("failed to snapshot container", "error", err, "env_id", envID)
		return nil, fmt.Errorf("%w: %v", ErrCreate, err)
	}

	snap := &Snapshot{
		ID:            snapID,
		TenantID:      tenantID,
		UserID:        userID,
		EnvironmentID: envID,
		ImageID:       imageID,
		Label:         label,
		CreatedAt:     time.Now(),
	}

	if err := s.repo.CreateSnapshot(ctx, snap); err != nil {
		s.logger.Error("failed to store snapshot", "error", err, "snap_id", snapID)
		if delErr := s.runtime.DeleteSnapshotImage(ctx, imageID); delErr != nil {
			s.logger.Error("failed to clean up snapshot image after store error", "error", delErr, "image_id", imageID)
		}
		return nil, fmt.Errorf("%w: %v", ErrStore, err)
	}

	s.logger.Info("snapshot created", "snap_id", snapID, "env_id", envID)
	return snap, nil
}

func (s *Service) List(ctx context.Context, userID string) ([]*Snapshot, error) {
	snaps, err := s.repo.ListSnapshots(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	return snaps, nil
}

func (s *Service) Get(ctx context.Context, id, userID string) (*Snapshot, error) {
	snap, err := s.repo.GetSnapshot(ctx, id, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %v", ErrGet, err)
	}
	return snap, nil
}

func (s *Service) ListTenant(ctx context.Context, tenantID string) ([]*Snapshot, error) {
	snaps, err := s.repo.ListSnapshotsByTenant(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrList, err)
	}
	return snaps, nil
}

func (s *Service) Delete(ctx context.Context, id, userID string) error {
	snap, err := s.repo.GetSnapshot(ctx, id, userID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return fmt.Errorf("%w: %v", ErrGet, err)
	}

	if err := s.runtime.DeleteSnapshotImage(ctx, snap.ImageID); err != nil {
		s.logger.Warn("failed to delete snapshot image (may already be removed)", "error", err, "image_id", snap.ImageID)
	}

	if err := s.repo.DeleteSnapshot(ctx, id, userID); err != nil {
		s.logger.Error("failed to delete snapshot record", "error", err, "snap_id", id)
		return fmt.Errorf("%w: %v", ErrDelete, err)
	}

	s.logger.Info("snapshot deleted", "snap_id", id)
	return nil
}
