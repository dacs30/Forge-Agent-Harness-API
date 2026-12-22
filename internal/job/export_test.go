package job

import (
	"context"

	"haas/internal/environment"
)

const (
	StartWindow  = startWindow
	StatusWindow = statusWindow
)

var Page = page

func (s *Service) Refresh(ctx context.Context, env *environment.Environment, j *Job) (*Job, error) {
	return s.refresh(ctx, env, j)
}

// StartLocks returns the number of environments with a start in progress.
func (s *Service) StartLocks() int { return len(s.starts.locks) }
