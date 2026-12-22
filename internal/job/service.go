package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"haas/internal/environment"
	"haas/internal/platform/id"
	"haas/internal/platform/telemetry"
)

var (
	ErrCommandRequired = errors.New("command is required")
	ErrInvalid         = errors.New("invalid job request")
	ErrLimit           = errors.New("too many unfinished jobs in this environment")
	ErrStart           = errors.New("failed to start job")
	ErrUnavailable     = errors.New("job state is temporarily unavailable")
	ErrStore           = errors.New("failed to access job records")
)

const (
	startTimeout = 30 * time.Second
	// A start that has not taken effect by now never will: it is well past
	// startTimeout, so the server handling it gave up or was restarted.
	startWindow = 2 * startTimeout
	// How long a start waits so that its response can show an early outcome,
	// such as a command that does not exist.
	settleTime = time.Second

	// A supervisor starts its command at once. If it is alive after this long but
	// its status is unreadable, the command is running and the file was damaged.
	statusWindow = 5 * time.Second
	// Bounds each look at a job, in case its container is blocked.
	runtimeTimeout = 10 * time.Second

	maxCommandBytes = 64 << 10
	maxPathBytes    = 4096

	DefaultLogRead = 64 << 10
	MaxLogRead     = 1 << 20
	maxLogOffset   = 1 << 53 // exact in JSON numbers
)

// Service manages background jobs. It keeps no job state of its own: the
// store holds records, and unfinished jobs are observed through the runtime on
// demand. That is what makes jobs independent of server restarts.
type Service struct {
	envs    *environment.Service
	repo    Repository
	runtime Runtime
	logger  *slog.Logger
	limits  Limits
	starts  keyedMutex
}

func NewService(envs *environment.Service, repo Repository, runtime Runtime, logger *slog.Logger, limits Limits) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{envs: envs, repo: repo, runtime: runtime, logger: logger, limits: limits.WithDefaults()}
}

func validate(req StartRequest) error {
	if len(req.Command) == 0 || req.Command[0] == "" {
		return ErrCommandRequired
	}
	size := 0
	for _, arg := range req.Command {
		size += len(arg) + 1
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: command contains a NUL byte", ErrInvalid)
		}
	}
	if size > maxCommandBytes {
		return fmt.Errorf("%w: command is larger than %d bytes", ErrInvalid, maxCommandBytes)
	}
	if strings.ContainsRune(req.WorkingDir, 0) || len(req.WorkingDir) > maxPathBytes {
		return fmt.Errorf("%w: invalid working_dir", ErrInvalid)
	}
	if req.TimeoutSeconds < 0 || req.TimeoutSeconds > math.MaxInt32 {
		return fmt.Errorf("%w: invalid timeout_seconds", ErrInvalid)
	}
	return nil
}

func (s *Service) Start(ctx context.Context, envID, userID string, req StartRequest) (job *Job, err error) {
	ctx, span := telemetry.Start(ctx, "service.job.start")
	defer func() { telemetry.End(span, err) }()
	env, err := s.envs.Running(ctx, envID, userID)
	if err != nil {
		return nil, err
	}
	if err := validate(req); err != nil {
		return nil, err
	}

	// One start at a time per environment keeps the limits exact.
	defer s.starts.lock(env.ID)()
	// Excludes the reaper until the stored record can speak for the job.
	release, err := s.envs.Use(env)
	if err != nil {
		return nil, err
	}
	defer release()
	// A client that disconnects must not leave a start half done.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()

	prune, err := s.admit(ctx, env)
	if err != nil {
		return nil, err
	}
	job = &Job{
		ID:             id.New("job", 16),
		EnvironmentID:  env.ID,
		Command:        req.Command,
		WorkingDir:     req.WorkingDir,
		TimeoutSeconds: req.TimeoutSeconds,
		CreatedAt:      time.Now(),
		Result:         Result{State: Starting},
	}
	if err := s.repo.CreateJob(ctx, job); err != nil {
		if errors.Is(err, environment.ErrNotFound) {
			return nil, environment.ErrNotRunning // destroyed meanwhile
		}
		return nil, fmt.Errorf("%w: %v", ErrStore, err)
	}
	if err := s.launch(ctx, env, job, prune); err != nil {
		// Nothing ran, so there is no job to report.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if delErr := s.repo.DeleteJobs(cleanup, env.ID, []string{job.ID}); delErr != nil {
			s.logger.Error("failed to delete record of a job that did not start", "error", delErr, "env_id", env.ID, "job_id", job.ID)
		}
		// Safe to log: it can name the supervisor, but never the command.
		s.logger.Error("failed to start job", "error", err, "env_id", env.ID, "job_id", job.ID)
		if errors.Is(err, environment.ErrHelperUnavailable) {
			return nil, environment.ErrHelperUnavailable
		}
		return nil, fmt.Errorf("%w: %v", ErrStart, err)
	}
	if err := s.repo.DeleteJobs(ctx, env.ID, prune); err != nil {
		s.logger.Warn("failed to delete old job records", "error", err, "env_id", env.ID)
	}
	s.envs.Touch(ctx, env)
	return s.settle(ctx, env, job), nil
}

// admit enforces the concurrency limit and picks finished jobs to discard.
func (s *Service) admit(ctx context.Context, env *environment.Environment) (prune []string, err error) {
	jobs, err := s.list(ctx, env)
	if err != nil {
		return nil, err
	}
	active, finished := 0, 0
	for _, j := range jobs { // newest first
		if !j.State.Terminal() {
			active++
		} else if finished++; finished > s.limits.Retention {
			prune = append(prune, j.ID)
		}
	}
	if active >= s.limits.MaxConcurrent {
		return nil, fmt.Errorf("%w: limit is %d; wait for or cancel one", ErrLimit, s.limits.MaxConcurrent)
	}
	return prune, nil
}

// launch returns an error only if the job is certain not to be running.
func (s *Service) launch(ctx context.Context, env *environment.Environment, job *Job, prune []string) error {
	execID, err := s.runtime.CreateJob(ctx, env.ContainerID, Spec{
		ID:          job.ID,
		Command:     job.Command,
		WorkingDir:  job.WorkingDir,
		Timeout:     time.Duration(job.TimeoutSeconds) * time.Second,
		CancelGrace: s.limits.CancelGrace,
		LogMaxBytes: s.limits.LogMaxMB << 20,
		Prune:       prune,
	})
	if err != nil {
		return err
	}
	// Record how to find the job before it can run.
	if ok, err := s.repo.SetJobExec(ctx, env.ID, job.ID, execID); err != nil {
		return err
	} else if !ok {
		return ErrNotFound
	}
	job.ExecID = execID
	if err := s.runtime.StartJob(ctx, execID); errors.Is(err, ErrNotStarted) {
		return err
	} else if err != nil {
		s.logger.Warn("job start is unconfirmed; it will be resolved by observation", "env_id", env.ID, "job_id", job.ID)
	}
	return nil
}

func (s *Service) settle(ctx context.Context, env *environment.Environment, job *Job) *Job {
	deadline := time.Now().Add(settleTime)
	for {
		seen, err := s.refresh(ctx, env, job)
		if err == nil {
			job = seen
		}
		if job.State != Starting || time.Now().After(deadline) {
			return job
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// refresh returns the job as it is now and stores the first final result seen.
func (s *Service) refresh(ctx context.Context, env *environment.Environment, job *Job) (*Job, error) {
	if job.State.Terminal() {
		return job, nil
	}
	seen := Observation{Result: Result{State: Starting}, Unstarted: true}
	if job.ExecID != "" { // otherwise it cannot have been started
		inspectCtx, cancel := context.WithTimeout(ctx, runtimeTimeout)
		defer cancel()
		var err error
		if seen, err = s.runtime.InspectJob(inspectCtx, env.ContainerID, job.ID, job.ExecID); err != nil {
			s.logger.Warn("failed to observe job", "error", err, "env_id", env.ID, "job_id", job.ID)
			return nil, ErrUnavailable
		}
	}
	now := time.Now()
	result := seen.Result
	if seen.Unstarted && now.Sub(job.CreatedAt) > startWindow {
		result = Result{State: Failed, Error: "the start was interrupted and the command never ran"}
	}
	if result.State == Starting && !seen.Unstarted && now.Sub(job.CreatedAt) > statusWindow {
		result.State = Running
	}
	// The container supplies these times, so keep them within what is possible.
	clamp := func(t *time.Time) *time.Time {
		if t == nil {
			return nil
		}
		c := *t
		if c.Before(job.CreatedAt) {
			c = job.CreatedAt
		}
		if c.After(now) {
			c = now
		}
		return &c
	}
	result.StartedAt, result.FinishedAt = clamp(result.StartedAt), clamp(result.FinishedAt)

	current := *job
	current.Result = result
	if !result.State.Terminal() {
		if job.CancelRequestedAt != nil && !seen.Unstarted {
			// The first delivery may have failed or raced with a restart.
			if err := s.deliverCancel(ctx, env, job.ID); err != nil {
				s.logger.Warn("failed to redeliver job cancellation", "error", err, "env_id", env.ID, "job_id", job.ID)
			}
		}
		return &current, nil
	}
	if result.FinishedAt == nil {
		current.FinishedAt = &now
	}
	stored, err := s.repo.FinishJob(ctx, env.ID, job.ID, current.Result)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStore, err)
	}
	if !stored { // someone else finished it first, or it was deleted
		return s.repo.GetJob(ctx, env.ID, job.ID)
	}
	s.envs.Touch(ctx, env) // the environment's idle period starts now
	s.logger.Info("job finished", "env_id", env.ID, "job_id", job.ID, "state", current.State)
	return &current, nil
}

func (s *Service) list(ctx context.Context, env *environment.Environment) ([]*Job, error) {
	jobs, err := s.repo.ListJobs(ctx, env.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStore, err)
	}
	current := make([]*Job, 0, len(jobs))
	for _, job := range jobs {
		job, err := s.refresh(ctx, env, job)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		current = append(current, job)
	}
	return current, nil
}

func (s *Service) List(ctx context.Context, envID, userID string) ([]*Job, error) {
	env, err := s.envs.Get(ctx, envID, userID)
	if err != nil {
		return nil, err
	}
	return s.list(ctx, env)
}

func (s *Service) get(ctx context.Context, envID, userID, jobID string) (*environment.Environment, *Job, error) {
	env, err := s.envs.Get(ctx, envID, userID)
	if err != nil {
		return nil, nil, err
	}
	job, err := s.repo.GetJob(ctx, env.ID, jobID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			err = fmt.Errorf("%w: %v", ErrStore, err)
		}
		return nil, nil, err
	}
	job, err = s.refresh(ctx, env, job)
	return env, job, err
}

func (s *Service) Get(ctx context.Context, envID, userID, jobID string) (*Job, error) {
	_, job, err := s.get(ctx, envID, userID, jobID)
	return job, err
}

func (s *Service) deliverCancel(ctx context.Context, env *environment.Environment, jobID string) error {
	ctx, cancel := context.WithTimeout(ctx, runtimeTimeout)
	defer cancel()
	return s.runtime.CancelJob(ctx, env.ContainerID, jobID)
}

// Cancel records the request and delivers it. It does not wait for the job to stop.
func (s *Service) Cancel(ctx context.Context, envID, userID, jobID string) (*Job, error) {
	env, job, err := s.get(ctx, envID, userID, jobID)
	if err != nil || job.State.Terminal() {
		return job, err
	}
	if _, err := s.repo.RequestJobCancel(ctx, env.ID, job.ID, time.Now()); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrStore, err)
	}
	if err := s.deliverCancel(ctx, env, job.ID); err != nil {
		s.logger.Warn("failed to deliver job cancellation", "error", err, "env_id", env.ID, "job_id", job.ID)
		return nil, ErrUnavailable // recorded; a retry or a later read delivers it
	}
	// Report the stored request, and the result if the job has just finished.
	stored, err := s.repo.GetJob(ctx, env.ID, job.ID)
	if err != nil {
		return nil, err
	}
	if !stored.State.Terminal() {
		stored.Result = job.Result
	}
	return stored, nil
}

func (s *Service) Logs(ctx context.Context, envID, userID, jobID, stream string, offset int64, limit int) (*Logs, error) {
	if stream != "stdout" && stream != "stderr" {
		return nil, fmt.Errorf("%w: stream must be stdout or stderr", ErrInvalid)
	}
	if offset < 0 || offset > maxLogOffset {
		return nil, fmt.Errorf("%w: invalid offset", ErrInvalid)
	}
	if limit < 1 || limit > MaxLogRead {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalid, MaxLogRead)
	}
	// Read the state before the log: if it is final, so is the log.
	env, job, err := s.get(ctx, envID, userID, jobID)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, runtimeTimeout)
	defer cancel()
	chunk, err := s.runtime.ReadJobLog(readCtx, env.ContainerID, job.ID, stream, offset, max(limit, utf8.UTFMax))
	if err != nil {
		s.logger.Warn("failed to read job log", "error", err, "env_id", env.ID, "job_id", job.ID)
		return nil, ErrUnavailable
	}
	return page(chunk, stream, offset, job.State.Terminal()), nil
}

// Active reports whether an environment has unfinished jobs. The reaper uses it
// before removing an idle environment.
func (s *Service) Active(ctx context.Context, env *environment.Environment) (bool, error) {
	jobs, err := s.repo.ListJobs(ctx, env.ID)
	if err != nil {
		return false, err
	}
	for _, job := range jobs {
		job, err := s.refresh(ctx, env, job)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !job.State.Terminal() {
			return true, nil
		}
	}
	return false, nil
}
