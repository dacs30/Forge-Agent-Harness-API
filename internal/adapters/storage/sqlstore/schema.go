package sqlstore

import "fmt"

const createUsersTable = `
CREATE TABLE IF NOT EXISTS users (
    id         TEXT   PRIMARY KEY,
    created_at BIGINT NOT NULL
)`

const createAPIKeysTable = `
CREATE TABLE IF NOT EXISTS api_keys (
    key_hash   TEXT   PRIMARY KEY,
    user_id    TEXT   NOT NULL REFERENCES users(id),
    created_at BIGINT NOT NULL
)`

const createEnvironmentsTable = `
CREATE TABLE IF NOT EXISTS environments (
    id                  TEXT   PRIMARY KEY,
    user_id             TEXT   NOT NULL DEFAULT '',
    tenant_id           TEXT   NOT NULL DEFAULT '',
    status              TEXT   NOT NULL,
    container_id        TEXT   NOT NULL DEFAULT '',
    created_at          BIGINT NOT NULL,
    last_used_at        BIGINT NOT NULL,
    expires_at          BIGINT NOT NULL,
    spec_image          TEXT   NOT NULL,
    spec_cpu            DOUBLE PRECISION NOT NULL,
    spec_memory_mb      BIGINT NOT NULL,
    spec_disk_mb        BIGINT NOT NULL,
    spec_network_policy TEXT   NOT NULL,
    spec_env_vars       TEXT   NOT NULL DEFAULT '{}'
)`

const createEnvironmentsUserIDIndex = `CREATE INDEX IF NOT EXISTS idx_environments_user_id ON environments(user_id)`
const createEnvironmentsTenantIDIndex = `CREATE INDEX IF NOT EXISTS idx_environments_tenant_id ON environments(tenant_id)`

const createSnapshotsTable = `
CREATE TABLE IF NOT EXISTS snapshots (
    id             TEXT   PRIMARY KEY,
    user_id        TEXT   NOT NULL DEFAULT '',
    tenant_id      TEXT   NOT NULL DEFAULT '',
    environment_id TEXT   NOT NULL DEFAULT '',
    image_id       TEXT   NOT NULL,
    label          TEXT   NOT NULL DEFAULT '',
    size           BIGINT NOT NULL DEFAULT 0,
    created_at     BIGINT NOT NULL
)`

const createSnapshotsUserIDIndex = `CREATE INDEX IF NOT EXISTS idx_snapshots_user_id ON snapshots(user_id)`
const createSnapshotsTenantIDIndex = `CREATE INDEX IF NOT EXISTS idx_snapshots_tenant_id ON snapshots(tenant_id)`

// createSkillsTable is parameterised by the binary column type, which differs
// between SQLite (BLOB) and PostgreSQL (BYTEA).
func createSkillsTable(blobType string) string {
	return `
CREATE TABLE IF NOT EXISTS skills (
    id         TEXT   PRIMARY KEY,
    user_id    TEXT   NOT NULL DEFAULT '',
    tenant_id  TEXT   NOT NULL DEFAULT '',
    name       TEXT   NOT NULL,
    archive    ` + blobType + ` NOT NULL,
    size       BIGINT NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    UNIQUE(user_id, name)
)`
}

const createSkillsUserIDIndex = `CREATE INDEX IF NOT EXISTS idx_skills_user_id ON skills(user_id)`
const createSkillsTenantIDIndex = `CREATE INDEX IF NOT EXISTS idx_skills_tenant_id ON skills(tenant_id)`

func (s *Store) migrate() error {
	// Phase 1: create tables (no-op if they already exist).
	blobType := "BLOB"
	if s.isPG {
		blobType = "BYTEA"
	}
	tablestmts := []string{
		createUsersTable,
		createAPIKeysTable,
		createEnvironmentsTable,
		createSnapshotsTable,
		createSkillsTable(blobType),
		createJobsTable,
	}
	if !s.isPG {
		tablestmts = append([]string{"PRAGMA foreign_keys = ON"}, tablestmts...)
	}
	for _, stmt := range tablestmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}

	// Phase 2: add any columns that are missing on pre-existing databases.
	// This MUST happen before index creation so the columns exist when indexed.
	for _, col := range []struct{ table, column, def string }{
		{"environments", "user_id", "TEXT NOT NULL DEFAULT ''"},
		{"environments", "tenant_id", "TEXT NOT NULL DEFAULT ''"},
		{"snapshots", "tenant_id", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.addColumnIfMissing(col.table, col.column, col.def); err != nil {
			return err
		}
	}

	// Phase 3: create indexes (columns are guaranteed to exist now).
	for _, stmt := range []string{
		createEnvironmentsUserIDIndex,
		createEnvironmentsTenantIDIndex,
		createSnapshotsUserIDIndex,
		createSnapshotsTenantIDIndex,
		createSkillsUserIDIndex,
		createSkillsTenantIDIndex,
		createJobsEnvironmentIndex,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}

	// Phase 4: backfill tenant_id from user_id for rows that predate this column.
	for _, table := range []string{"environments", "snapshots"} {
		if _, err := s.db.Exec(s.rebind("UPDATE " + table + " SET tenant_id = user_id WHERE tenant_id = ''")); err != nil {
			return err
		}
	}

	// Phase 5 (PostgreSQL only): drop the FK on user_id so end-user derived UUIDs
	// (which are not in the users table) can be stored without a violation.
	if s.isPG {
		for _, stmt := range []string{
			// PostgreSQL REAL rounds fractional CPU to float32. Widen legacy values
			// through their decimal representation to preserve common limits like 0.1.
			`DO $$ BEGIN IF EXISTS (SELECT FROM pg_attribute WHERE attrelid='environments'::regclass AND attname='spec_cpu' AND atttypid='real'::regtype) THEN
 ALTER TABLE environments ALTER COLUMN spec_cpu TYPE double precision USING spec_cpu::text::double precision;
 END IF; END $$`,
			"ALTER TABLE environments DROP CONSTRAINT IF EXISTS environments_user_id_fkey",
			"ALTER TABLE snapshots DROP CONSTRAINT IF EXISTS snapshots_user_id_fkey",
		} {
			if _, err := s.db.Exec(stmt); err != nil {
				return err
			}
		}
	}

	return nil
}

// addColumnIfMissing adds a column to a table only if it does not already exist.
// Handles the difference between PostgreSQL (IF NOT EXISTS) and SQLite (inspect then alter).
//
// Security note: table, column, and definition are always compile-time constants
// passed from migrate() — never derived from user input — so fmt.Sprintf is safe here.
//
// Concurrency note: migrate() is called once at startup before the server accepts
// connections, so there is no concurrent-migration race in practice.
func (s *Store) addColumnIfMissing(table, column, definition string) error {
	if s.isPG {
		_, err := s.db.Exec(fmt.Sprintf(
			"ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s", table, column, definition,
		))
		return err
	}
	// SQLite: check pragma first
	rows, err := s.db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, pk int
		var name, colType, notNull string
		var dflt *string // nullable
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil // already exists
		}
	}
	_, err = s.db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, definition))
	return err
}
