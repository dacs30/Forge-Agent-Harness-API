package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"haas/internal/domain"
	"haas/internal/environment"
	"haas/internal/store"
)

// Job times are Unix milliseconds: jobs are often shorter than a second.
const createJobsTable = `
CREATE TABLE IF NOT EXISTS jobs (
    id                  TEXT   PRIMARY KEY,
    environment_id      TEXT   NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    command             TEXT   NOT NULL,
    working_dir         TEXT   NOT NULL,
    timeout_seconds     BIGINT NOT NULL,
    exec_id             TEXT   NOT NULL,
    created_at          BIGINT NOT NULL,
    cancel_requested_at BIGINT,
    state               TEXT   NOT NULL,
    finished            BOOLEAN NOT NULL,
    exit_code           BIGINT,
    signal              BIGINT NOT NULL,
    error               TEXT   NOT NULL,
    started_at          BIGINT,
    finished_at         BIGINT,
    stdout_bytes        BIGINT NOT NULL,
    stderr_bytes        BIGINT NOT NULL
)`

const createJobsEnvironmentIndex = `CREATE INDEX IF NOT EXISTS idx_jobs_environment_id ON jobs(environment_id)`

const jobColumns = `id, environment_id, command, working_dir, timeout_seconds, exec_id, created_at, cancel_requested_at,
	state, exit_code, signal, error, started_at, finished_at, stdout_bytes, stderr_bytes`

func millis(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

func (s *Store) CreateJob(ctx context.Context, job *domain.Job) error {
	command, err := json.Marshal(job.Command)
	if err != nil {
		return err
	}
	// The casts let PostgreSQL type parameters that are not in a VALUES list.
	res, err := s.db.ExecContext(ctx, s.rebind(`
		INSERT INTO jobs (id, environment_id, command, working_dir, timeout_seconds, exec_id, created_at,
			state, finished, signal, error, stdout_bytes, stderr_bytes)
		SELECT CAST(? AS TEXT), id, CAST(? AS TEXT), CAST(? AS TEXT), CAST(? AS BIGINT), '', CAST(? AS BIGINT),
			CAST(? AS TEXT), FALSE, 0, '', 0, 0
		FROM environments WHERE id = ? AND status = 'running'`),
		job.ID, string(command), job.WorkingDir, job.TimeoutSeconds, job.CreatedAt.UnixMilli(), string(job.State), job.EnvironmentID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return environment.ErrNotFound
	}
	return nil
}

func scanJob(row interface{ Scan(...any) error }) (*domain.Job, error) {
	var (
		j                           domain.Job
		command, state              string
		created                     int64
		cancelled, started, stopped sql.NullInt64
		exitCode                    sql.NullInt64
	)
	if err := row.Scan(&j.ID, &j.EnvironmentID, &command, &j.WorkingDir, &j.TimeoutSeconds, &j.ExecID, &created, &cancelled,
		&state, &exitCode, &j.Signal, &j.Error, &started, &stopped, &j.StdoutBytes, &j.StderrBytes); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(command), &j.Command); err != nil {
		return nil, err
	}
	j.State = domain.JobState(state)
	j.CreatedAt = time.UnixMilli(created)
	for _, f := range []struct {
		from sql.NullInt64
		to   **time.Time
	}{{cancelled, &j.CancelRequestedAt}, {started, &j.StartedAt}, {stopped, &j.FinishedAt}} {
		if f.from.Valid {
			t := time.UnixMilli(f.from.Int64)
			*f.to = &t
		}
	}
	if exitCode.Valid {
		code := int(exitCode.Int64)
		j.ExitCode = &code
	}
	return &j, nil
}

func (s *Store) GetJob(ctx context.Context, envID, id string) (*domain.Job, error) {
	job, err := scanJob(s.db.QueryRowContext(ctx, s.rebind(`SELECT `+jobColumns+` FROM jobs WHERE environment_id = ? AND id = ?`), envID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrJobNotFound
	}
	return job, err
}

func (s *Store) ListJobs(ctx context.Context, envID string) ([]*domain.Job, error) {
	rows, err := s.db.QueryContext(ctx, s.rebind(`SELECT `+jobColumns+` FROM jobs WHERE environment_id = ? ORDER BY created_at DESC, id DESC`), envID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	jobs := []*domain.Job{}
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) updateJob(ctx context.Context, set, envID, id string, args ...any) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.rebind(`UPDATE jobs SET `+set+` WHERE environment_id = ? AND id = ? AND NOT finished`), append(args, envID, id)...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) SetJobExec(ctx context.Context, envID, id, execID string) (bool, error) {
	return s.updateJob(ctx, `exec_id = ?`, envID, id, execID)
}

func (s *Store) RequestJobCancel(ctx context.Context, envID, id string, at time.Time) (bool, error) {
	return s.updateJob(ctx, `cancel_requested_at = COALESCE(cancel_requested_at, ?)`, envID, id, at.UnixMilli())
}

func (s *Store) FinishJob(ctx context.Context, envID, id string, r domain.JobResult) (bool, error) {
	var exitCode any
	if r.ExitCode != nil {
		exitCode = *r.ExitCode
	}
	return s.updateJob(ctx, `finished = TRUE, state = ?, exit_code = ?, signal = ?, error = ?, started_at = ?, finished_at = ?, stdout_bytes = ?, stderr_bytes = ?`,
		envID, id, string(r.State), exitCode, r.Signal, r.Error, millis(r.StartedAt), millis(r.FinishedAt), r.StdoutBytes, r.StderrBytes)
}

func (s *Store) DeleteJobs(ctx context.Context, envID string, ids []string) error {
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, s.rebind(`DELETE FROM jobs WHERE environment_id = ? AND id = ?`), envID, id); err != nil {
			return err
		}
	}
	return nil
}
