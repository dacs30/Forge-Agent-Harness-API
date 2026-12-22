package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"haas/internal/environment"
)

func (s *Store) BootstrapUser(ctx context.Context, keyHash, userID string) error {
	now := time.Now().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // error irrelevant after commit or on rollback path

	upsertUser := s.rebind(`
		INSERT INTO users (id, created_at) VALUES (?, ?)
		ON CONFLICT (id) DO NOTHING`)
	if _, err := tx.ExecContext(ctx, upsertUser, userID, now); err != nil {
		return fmt.Errorf("upsert user: %w", err)
	}

	upsertKey := s.rebind(`
		INSERT INTO api_keys (key_hash, user_id, created_at) VALUES (?, ?, ?)
		ON CONFLICT (key_hash) DO UPDATE SET user_id = EXCLUDED.user_id`)
	if _, err := tx.ExecContext(ctx, upsertKey, keyHash, userID, now); err != nil {
		return fmt.Errorf("upsert api_key: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (s *Store) Admit(ctx context.Context, env *environment.Environment, q environment.Quota) error {
	if q == (environment.Quota{}) {
		return s.Create(ctx, env)
	}
	// Acquire the SQLite write lock before reading, even for an empty tenant.
	lock := "UPDATE environments SET id=id WHERE 0"
	var args []any
	opts := &sql.TxOptions{}
	if s.isPG {
		// A separate read-committed statement after the lock sees the previous
		// holder's commit, including when other replicas race the first insert.
		opts.Isolation = sql.LevelReadCommitted
		lock = "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))"
		args = []any{env.TenantID}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // No-op after commit.
	if _, err := tx.ExecContext(ctx, lock, args...); err != nil {
		return err
	}
	var u environment.Usage
	query := s.rebind(`SELECT COUNT(*), COALESCE(SUM(CAST(FLOOR(spec_cpu*1000000000) AS BIGINT)),0), COALESCE(SUM(spec_memory_mb),0) FROM environments WHERE tenant_id=?`)
	if err := tx.QueryRowContext(ctx, query, env.TenantID).Scan(&u.Environments, &u.NanoCPU, &u.MemoryMB); err != nil {
		return err
	}
	if err := u.Check(q, env.Spec); err != nil {
		return err
	}
	if err := s.insert(ctx, tx, env); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Create(ctx context.Context, env *environment.Environment) error {
	return s.insert(ctx, s.db, env)
}

func (s *Store) insert(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, env *environment.Environment) error {
	envVars, err := marshalEnvVars(env.Spec.EnvVars)
	if err != nil {
		return err
	}
	q := s.rebind(`
		INSERT INTO environments
			(id, user_id, tenant_id, status, container_id, created_at, last_used_at, expires_at,
			 spec_image, spec_cpu, spec_memory_mb, spec_disk_mb, spec_network_policy, spec_env_vars)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	_, err = db.ExecContext(ctx, q,
		env.ID, env.UserID, env.TenantID, string(env.Status), env.ContainerID,
		env.CreatedAt.Unix(), env.LastUsedAt.Unix(), env.ExpiresAt.Unix(),
		env.Spec.Image, env.Spec.CPU, env.Spec.MemoryMB, env.Spec.DiskMB,
		string(env.Spec.NetworkPolicy), envVars,
	)
	return err
}

// Get returns the environment by ID. If userID is non-empty, it must match — otherwise environment.ErrNotFound.
func (s *Store) Get(ctx context.Context, id, userID string) (*environment.Environment, error) {
	var (
		q    string
		args []any
	)
	if userID == "" {
		q = s.rebind(`SELECT id, user_id, tenant_id, status, container_id, created_at, last_used_at, expires_at,
			spec_image, spec_cpu, spec_memory_mb, spec_disk_mb, spec_network_policy, spec_env_vars
			FROM environments WHERE id = ?`)
		args = []any{id}
	} else {
		q = s.rebind(`SELECT id, user_id, tenant_id, status, container_id, created_at, last_used_at, expires_at,
			spec_image, spec_cpu, spec_memory_mb, spec_disk_mb, spec_network_policy, spec_env_vars
			FROM environments WHERE id = ? AND user_id = ?`)
		args = []any{id, userID}
	}
	row := s.db.QueryRowContext(ctx, q, args...)
	env, err := scanEnv(row)
	if err == sql.ErrNoRows {
		return nil, environment.ErrNotFound
	}
	return env, err
}

func (s *Store) Update(ctx context.Context, env *environment.Environment) error {
	envVars, err := marshalEnvVars(env.Spec.EnvVars)
	if err != nil {
		return err
	}
	q := s.rebind(`
		UPDATE environments SET
			status = ?, container_id = ?, last_used_at = ?, expires_at = ?,
			spec_cpu = ?, spec_memory_mb = ?, spec_disk_mb = ?, spec_env_vars = ?
		WHERE id = ? AND user_id = ?`)
	res, err := s.db.ExecContext(ctx, q,
		string(env.Status), env.ContainerID, env.LastUsedAt.Unix(), env.ExpiresAt.Unix(),
		env.Spec.CPU, env.Spec.MemoryMB, env.Spec.DiskMB, envVars,
		env.ID, env.UserID,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return environment.ErrNotFound
	}
	return nil
}

// Delete removes the environment. If userID is non-empty, it must match — otherwise environment.ErrNotFound.
// Pass userID="" for admin/reaper use (removes regardless of owner).
func (s *Store) Delete(ctx context.Context, id, userID string) error {
	var (
		q    string
		args []any
	)
	if userID == "" {
		q = s.rebind(`DELETE FROM environments WHERE id = ?`)
		args = []any{id}
	} else {
		q = s.rebind(`DELETE FROM environments WHERE id = ? AND user_id = ?`)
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
		return environment.ErrNotFound
	}
	return nil
}

func (s *Store) CountRunning(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, s.rebind(`SELECT COUNT(*) FROM environments WHERE status = ?`), environment.StatusRunning).Scan(&n)
	return n, err
}

// List returns environments. If userID is non-empty, only that user's environments are returned.
func (s *Store) List(ctx context.Context, userID string) ([]*environment.Environment, error) {
	var (
		q    string
		args []any
	)
	base := `SELECT id, user_id, tenant_id, status, container_id, created_at, last_used_at, expires_at,
		spec_image, spec_cpu, spec_memory_mb, spec_disk_mb, spec_network_policy, spec_env_vars
		FROM environments`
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
	return scanEnvs(rows)
}

// ListByTenant returns all environments for a tenant across all end-users.
func (s *Store) ListByTenant(ctx context.Context, tenantID string) ([]*environment.Environment, error) {
	q := s.rebind(`SELECT id, user_id, tenant_id, status, container_id, created_at, last_used_at, expires_at,
		spec_image, spec_cpu, spec_memory_mb, spec_disk_mb, spec_network_policy, spec_env_vars
		FROM environments WHERE tenant_id = ?`)
	rows, err := s.db.QueryContext(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEnvs(rows)
}

func (s *Store) Touch(ctx context.Context, id, userID string) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, s.rebind(`UPDATE environments SET last_used_at=? WHERE id=? AND user_id=? AND status='running' AND last_used_at < ?`), now, id, userID, now)
	return err
}

func (s *Store) ListExpired(ctx context.Context) ([]*environment.Environment, error) {
	now := time.Now()
	idleCutoff := now.Add(-s.idleTimeout).Unix()
	expiryCutoff := now.Unix()

	q := s.rebind(`
		SELECT id, user_id, tenant_id, status, container_id, created_at, last_used_at, expires_at,
			spec_image, spec_cpu, spec_memory_mb, spec_disk_mb, spec_network_policy, spec_env_vars
		FROM environments
		WHERE status NOT IN ('stopped', 'destroyed')
		AND (last_used_at < ? OR expires_at < ?)`)
	rows, err := s.db.QueryContext(ctx, q, idleCutoff, expiryCutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	envs, err := scanEnvs(rows)
	return s.FilterIdle(envs), err
}

func scanEnv(row scanner) (*environment.Environment, error) {
	var (
		env           environment.Environment
		status        string
		networkPolicy string
		createdAt     int64
		lastUsedAt    int64
		expiresAt     int64
		envVarsJSON   string
	)
	err := row.Scan(
		&env.ID, &env.UserID, &env.TenantID, &status, &env.ContainerID,
		&createdAt, &lastUsedAt, &expiresAt,
		&env.Spec.Image, &env.Spec.CPU, &env.Spec.MemoryMB, &env.Spec.DiskMB,
		&networkPolicy, &envVarsJSON,
	)
	if err != nil {
		return nil, err
	}
	env.Status = environment.Status(status)
	env.Spec.NetworkPolicy = environment.NetworkPolicy(networkPolicy)
	env.CreatedAt = time.Unix(createdAt, 0).UTC()
	env.LastUsedAt = time.Unix(lastUsedAt, 0).UTC()
	env.ExpiresAt = time.Unix(expiresAt, 0).UTC()
	env.Spec.EnvVars, err = unmarshalEnvVars(envVarsJSON)
	if err != nil {
		return nil, err
	}
	return &env, nil
}

func scanEnvs(rows *sql.Rows) ([]*environment.Environment, error) {
	var envs []*environment.Environment
	for rows.Next() {
		env, err := scanEnv(rows)
		if err != nil {
			return nil, err
		}
		envs = append(envs, env)
	}
	return envs, rows.Err()
}

func marshalEnvVars(m map[string]string) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal env_vars: %w", err)
	}
	return string(b), nil
}

func unmarshalEnvVars(s string) (map[string]string, error) {
	if s == "" || s == "{}" {
		return nil, nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, fmt.Errorf("unmarshal env_vars: %w", err)
	}
	return m, nil
}
