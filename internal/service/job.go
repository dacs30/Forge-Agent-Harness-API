package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"haas/internal/domain"
	"haas/internal/engine"
	"haas/internal/environment"
	"haas/internal/platform/config"
	"haas/internal/platform/id"
	"haas/internal/platform/telemetry"
	"haas/internal/store"
)

var (
	ErrJobInvalid     = errors.New("invalid job request")
	ErrJobLimit       = errors.New("too many unfinished jobs in this environment")
	ErrJobStart       = errors.New("failed to start job")
	ErrJobUnavailable = errors.New("job state is temporarily unavailable")
	ErrJobStore       = errors.New("failed to access job records")
)

const (
	jobStartTimeout = 30 * time.Second
	// A start that has not taken effect by now never will: it is well past
	// jobStartTimeout, so the server handling it gave up or was restarted.
	jobStartWindow = 2 * jobStartTimeout
	// How long a start waits so that its response can show an early outcome,
	// such as a command that does not exist.
	jobSettleTime = time.Second

	// A supervisor starts its command at once. If it is alive after this long but
	// its status is unreadable, the command is running and the file was damaged.
	jobStatusWindow = 5 * time.Second
	// Bounds each look at a job, in case its container is blocked.
	jobEngineTimeout = 10 * time.Second

	maxJobCommandBytes = 64 << 10
	maxJobPathBytes    = 4096

	DefaultJobLogRead = 64 << 10
	MaxJobLogRead     = 1 << 20
	maxJobLogOffset   = 1 << 53 // exact in JSON numbers
)

// JobService manages background jobs. It keeps no job state of its own: the
// store holds records, and unfinished jobs are observed through the engine on
// demand. That is what makes jobs independent of server restarts.
type JobService struct {
	store  store.Store
	engine engine.Engine
	logger *slog.Logger
	limits config.JobLimits
	starts keyedMutex
}

func NewJobService(s store.Store, e engine.Engine, logger *slog.Logger, cfg *config.Config) *JobService {
	if logger == nil {
		logger = slog.Default()
	}
	return &JobService{store: s, engine: e, logger: logger, limits: cfg.Jobs.WithDefaults()}
}

func (s *JobService) environment(ctx context.Context, envID, userID string) (*environment.Environment, error) {
	env, err := s.store.Get(ctx, envID, userID)
	if err != nil && !errors.Is(err, environment.ErrNotFound) {
		return nil, fmt.Errorf("%w: %v", environment.ErrGet, err)
	}
	return env, err
}

func validateJob(req domain.JobStartRequest) error {
	if len(req.Command) == 0 || req.Command[0] == "" {
		return ErrCommandRequired
	}
	size := 0
	for _, arg := range req.Command {
		size += len(arg) + 1
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%w: command contains a NUL byte", ErrJobInvalid)
		}
	}
	if size > maxJobCommandBytes {
		return fmt.Errorf("%w: command is larger than %d bytes", ErrJobInvalid, maxJobCommandBytes)
	}
	if strings.ContainsRune(req.WorkingDir, 0) || len(req.WorkingDir) > maxJobPathBytes {
		return fmt.Errorf("%w: invalid working_dir", ErrJobInvalid)
	}
	if req.TimeoutSeconds < 0 || req.TimeoutSeconds > math.MaxInt32 {
		return fmt.Errorf("%w: invalid timeout_seconds", ErrJobInvalid)
	}
	return nil
}

func (s *JobService) Start(ctx context.Context, envID, userID string, req domain.JobStartRequest) (job *domain.Job, err error) {
	ctx, span := telemetry.Start(ctx, "service.job.start")
	defer func() { telemetry.End(span, err) }()
	env, err := s.environment(ctx, envID, userID)
	if err != nil {
		return nil, err
	}
	if env.Status != environment.StatusRunning {
		return nil, environment.ErrNotRunning
	}
	if err := validateJob(req); err != nil {
		return nil, err
	}

	// One start at a time per environment keeps the limits exact.
	defer s.starts.lock(env.ID)()
	// Excludes the reaper until the stored record can speak for the job.
	release := s.store.BeginCommand(env.ID)
	if release == nil {
		return nil, environment.ErrNotRunning
	}
	defer release()
	// A client that disconnects must not leave a start half done.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobStartTimeout)
	defer cancel()

	prune, err := s.admit(ctx, env)
	if err != nil {
		return nil, err
	}
	job = &domain.Job{
		ID:             id.New("job", 16),
		EnvironmentID:  env.ID,
		Command:        req.Command,
		WorkingDir:     req.WorkingDir,
		TimeoutSeconds: req.TimeoutSeconds,
		CreatedAt:      time.Now(),
		JobResult:      domain.JobResult{State: domain.JobStarting},
	}
	if err := s.store.CreateJob(ctx, job); err != nil {
		if errors.Is(err, environment.ErrNotFound) {
			return nil, environment.ErrNotRunning // destroyed meanwhile
		}
		return nil, fmt.Errorf("%w: %v", ErrJobStore, err)
	}
	if err := s.launch(ctx, env, job, prune); err != nil {
		// Nothing ran, so there is no job to report.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if delErr := s.store.DeleteJobs(cleanup, env.ID, []string{job.ID}); delErr != nil {
			s.logger.Error("failed to delete record of a job that did not start", "error", delErr, "env_id", env.ID, "job_id", job.ID)
		}
		// Safe to log: it can name the supervisor, but never the command.
		s.logger.Error("failed to start job", "error", err, "env_id", env.ID, "job_id", job.ID)
		if errors.Is(err, environment.ErrHelperUnavailable) {
			return nil, environment.ErrHelperUnavailable
		}
		return nil, fmt.Errorf("%w: %v", ErrJobStart, err)
	}
	if err := s.store.DeleteJobs(ctx, env.ID, prune); err != nil {
		s.logger.Warn("failed to delete old job records", "error", err, "env_id", env.ID)
	}
	s.touch(ctx, env)
	return s.settle(ctx, env, job), nil
}

// admit enforces the concurrency limit and picks finished jobs to discard.
func (s *JobService) admit(ctx context.Context, env *environment.Environment) (prune []string, err error) {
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
		return nil, fmt.Errorf("%w: limit is %d; wait for or cancel one", ErrJobLimit, s.limits.MaxConcurrent)
	}
	return prune, nil
}

// launch returns an error only if the job is certain not to be running.
func (s *JobService) launch(ctx context.Context, env *environment.Environment, job *domain.Job, prune []string) error {
	execID, err := s.engine.CreateJob(ctx, env.ContainerID, domain.JobSpec{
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
	if ok, err := s.store.SetJobExec(ctx, env.ID, job.ID, execID); err != nil {
		return err
	} else if !ok {
		return store.ErrJobNotFound
	}
	job.ExecID = execID
	if err := s.engine.StartJob(ctx, execID); errors.Is(err, engine.ErrJobNotStarted) {
		return err
	} else if err != nil {
		s.logger.Warn("job start is unconfirmed; it will be resolved by observation", "env_id", env.ID, "job_id", job.ID)
	}
	return nil
}

func (s *JobService) settle(ctx context.Context, env *environment.Environment, job *domain.Job) *domain.Job {
	deadline := time.Now().Add(jobSettleTime)
	for {
		seen, err := s.refresh(ctx, env, job)
		if err == nil {
			job = seen
		}
		if job.State != domain.JobStarting || time.Now().After(deadline) {
			return job
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func (s *JobService) touch(ctx context.Context, env *environment.Environment) {
	if err := s.store.Touch(ctx, env.ID, env.UserID); err != nil {
		s.logger.Warn("failed to update environment last used time", "error", err, "env_id", env.ID)
	}
}

// refresh returns the job as it is now and stores the first final result seen.
func (s *JobService) refresh(ctx context.Context, env *environment.Environment, job *domain.Job) (*domain.Job, error) {
	if job.State.Terminal() {
		return job, nil
	}
	seen := engine.JobObservation{JobResult: domain.JobResult{State: domain.JobStarting}, Unstarted: true}
	if job.ExecID != "" { // otherwise it cannot have been started
		inspectCtx, cancel := context.WithTimeout(ctx, jobEngineTimeout)
		defer cancel()
		var err error
		if seen, err = s.engine.InspectJob(inspectCtx, env.ContainerID, job.ID, job.ExecID); err != nil {
			s.logger.Warn("failed to observe job", "error", err, "env_id", env.ID, "job_id", job.ID)
			return nil, ErrJobUnavailable
		}
	}
	now := time.Now()
	result := seen.JobResult
	if seen.Unstarted && now.Sub(job.CreatedAt) > jobStartWindow {
		result = domain.JobResult{State: domain.JobFailed, Error: "the start was interrupted and the command never ran"}
	}
	if result.State == domain.JobStarting && !seen.Unstarted && now.Sub(job.CreatedAt) > jobStatusWindow {
		result.State = domain.JobRunning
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
	current.JobResult = result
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
	stored, err := s.store.FinishJob(ctx, env.ID, job.ID, current.JobResult)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrJobStore, err)
	}
	if !stored { // someone else finished it first, or it was deleted
		return s.store.GetJob(ctx, env.ID, job.ID)
	}
	s.touch(ctx, env) // the environment's idle period starts now
	s.logger.Info("job finished", "env_id", env.ID, "job_id", job.ID, "state", current.State)
	return &current, nil
}

func (s *JobService) list(ctx context.Context, env *environment.Environment) ([]*domain.Job, error) {
	jobs, err := s.store.ListJobs(ctx, env.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrJobStore, err)
	}
	current := make([]*domain.Job, 0, len(jobs))
	for _, job := range jobs {
		job, err := s.refresh(ctx, env, job)
		if errors.Is(err, store.ErrJobNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		current = append(current, job)
	}
	return current, nil
}

func (s *JobService) List(ctx context.Context, envID, userID string) ([]*domain.Job, error) {
	env, err := s.environment(ctx, envID, userID)
	if err != nil {
		return nil, err
	}
	return s.list(ctx, env)
}

func (s *JobService) get(ctx context.Context, envID, userID, jobID string) (*environment.Environment, *domain.Job, error) {
	env, err := s.environment(ctx, envID, userID)
	if err != nil {
		return nil, nil, err
	}
	job, err := s.store.GetJob(ctx, env.ID, jobID)
	if err != nil {
		if !errors.Is(err, store.ErrJobNotFound) {
			err = fmt.Errorf("%w: %v", ErrJobStore, err)
		}
		return nil, nil, err
	}
	job, err = s.refresh(ctx, env, job)
	return env, job, err
}

func (s *JobService) Get(ctx context.Context, envID, userID, jobID string) (*domain.Job, error) {
	_, job, err := s.get(ctx, envID, userID, jobID)
	return job, err
}

func (s *JobService) deliverCancel(ctx context.Context, env *environment.Environment, jobID string) error {
	ctx, cancel := context.WithTimeout(ctx, jobEngineTimeout)
	defer cancel()
	return s.engine.CancelJob(ctx, env.ContainerID, jobID)
}

// Cancel records the request and delivers it. It does not wait for the job to stop.
func (s *JobService) Cancel(ctx context.Context, envID, userID, jobID string) (*domain.Job, error) {
	env, job, err := s.get(ctx, envID, userID, jobID)
	if err != nil || job.State.Terminal() {
		return job, err
	}
	if _, err := s.store.RequestJobCancel(ctx, env.ID, job.ID, time.Now()); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrJobStore, err)
	}
	if err := s.deliverCancel(ctx, env, job.ID); err != nil {
		s.logger.Warn("failed to deliver job cancellation", "error", err, "env_id", env.ID, "job_id", job.ID)
		return nil, ErrJobUnavailable // recorded; a retry or a later read delivers it
	}
	// Report the stored request, and the result if the job has just finished.
	stored, err := s.store.GetJob(ctx, env.ID, job.ID)
	if err != nil {
		return nil, err
	}
	if !stored.State.Terminal() {
		stored.JobResult = job.JobResult
	}
	return stored, nil
}

func (s *JobService) Logs(ctx context.Context, envID, userID, jobID, stream string, offset int64, limit int) (*domain.JobLogs, error) {
	if stream != "stdout" && stream != "stderr" {
		return nil, fmt.Errorf("%w: stream must be stdout or stderr", ErrJobInvalid)
	}
	if offset < 0 || offset > maxJobLogOffset {
		return nil, fmt.Errorf("%w: invalid offset", ErrJobInvalid)
	}
	if limit < 1 || limit > MaxJobLogRead {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", ErrJobInvalid, MaxJobLogRead)
	}
	// Read the state before the log: if it is final, so is the log.
	env, job, err := s.get(ctx, envID, userID, jobID)
	if err != nil {
		return nil, err
	}
	readCtx, cancel := context.WithTimeout(ctx, jobEngineTimeout)
	defer cancel()
	chunk, err := s.engine.ReadJobLog(readCtx, env.ContainerID, job.ID, stream, offset, max(limit, utf8.UTFMax))
	if err != nil {
		s.logger.Warn("failed to read job log", "error", err, "env_id", env.ID, "job_id", job.ID)
		return nil, ErrJobUnavailable
	}
	return page(chunk, stream, offset, job.State.Terminal()), nil
}

// page encodes a chunk without splitting a character that is still arriving.
func page(chunk domain.JobLogChunk, stream string, offset int64, final bool) *domain.JobLogs {
	data := chunk.Data
	atEnd := final && (len(data) == 0 || chunk.Offset+int64(len(data)) >= chunk.End)
	if !atEnd {
		data = data[:len(data)-incompleteRune(data)]
	}
	logs := &domain.JobLogs{
		Stream:       stream,
		Encoding:     "utf-8",
		Data:         string(data),
		Offset:       chunk.Offset,
		NextOffset:   chunk.Offset + int64(len(data)),
		SkippedBytes: max(chunk.Offset-offset, 0),
		DroppedBytes: chunk.Dropped,
		EOF:          atEnd,
	}
	if !utf8.Valid(data) {
		logs.Encoding, logs.Data = "base64", base64.StdEncoding.EncodeToString(data)
	}
	return logs
}

// incompleteRune returns the length of a truncated UTF-8 sequence at the end of b.
func incompleteRune(b []byte) int {
	for n := 1; n < utf8.UTFMax && n <= len(b); n++ {
		if tail := b[len(b)-n:]; utf8.RuneStart(tail[0]) {
			if utf8.FullRune(tail) {
				return 0
			}
			return n
		}
	}
	return 0
}

// Active reports whether an environment has unfinished jobs. The reaper uses it
// before removing an idle environment.
func (s *JobService) Active(ctx context.Context, env *environment.Environment) (bool, error) {
	jobs, err := s.store.ListJobs(ctx, env.ID)
	if err != nil {
		return false, err
	}
	for _, job := range jobs {
		job, err := s.refresh(ctx, env, job)
		if errors.Is(err, store.ErrJobNotFound) {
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

// keyedMutex locks by key and keeps no entry for keys not in use.
type keyedMutex struct {
	mu    sync.Mutex
	locks map[string]*keyedLock
}

type keyedLock struct {
	sync.Mutex
	users int
}

func (k *keyedMutex) lock(key string) (unlock func()) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = make(map[string]*keyedLock)
	}
	l := k.locks[key]
	if l == nil {
		l = &keyedLock{}
		k.locks[key] = l
	}
	l.users++
	k.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		defer k.mu.Unlock()
		if l.users--; l.users == 0 {
			delete(k.locks, key)
		}
	}
}
