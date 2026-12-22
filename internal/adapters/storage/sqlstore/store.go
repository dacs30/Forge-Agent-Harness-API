package sqlstore

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"haas/internal/environment"

	"github.com/google/uuid"
)

// Store is a database/sql-backed Store compatible with both SQLite and PostgreSQL.
// Times are stored as Unix seconds (BIGINT) to avoid driver/timezone inconsistencies.
// EnvVars are stored as a JSON blob.
type Store struct {
	environment.Activity
	db          *sql.DB
	isPG        bool // true = use $N placeholders; false = use ?
	idleTimeout time.Duration
	maxLifetime time.Duration
}

// New runs schema migrations and returns a ready Store.
// driver should be the value passed to sql.Open ("sqlite" or "pgx").
func New(db *sql.DB, driver string, idleTimeout, maxLifetime time.Duration) (*Store, error) {
	s := &Store{
		db:          db,
		isPG:        strings.HasPrefix(driver, "pgx") || strings.HasPrefix(driver, "postgres"),
		idleTimeout: idleTimeout,
		maxLifetime: maxLifetime,
	}
	if !s.isPG {
		// Serialize local SQLite writers and keep :memory: on a single database.
		db.SetMaxOpenConns(1)
	}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// DefaultDeploymentID scopes ordinary container operations to this database.
// It does not enable orphan removal, which requires explicit configuration.
func (s *Store) DefaultDeploymentID() (string, error) {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS haas_deployment (singleton INTEGER PRIMARY KEY, owner_id TEXT NOT NULL)`); err != nil {
		return "", err
	}
	if _, err := s.db.Exec(s.rebind(`INSERT INTO haas_deployment (singleton,owner_id) VALUES (1,?) ON CONFLICT (singleton) DO NOTHING`), uuid.NewString()); err != nil {
		return "", err
	}
	var id string
	err := s.db.QueryRow(`SELECT owner_id FROM haas_deployment WHERE singleton=1`).Scan(&id)
	return id, err
}

// rebind replaces ? placeholders with $1, $2, ... for PostgreSQL.
// It skips ? characters that appear inside single-quoted string literals.
func (s *Store) rebind(q string) string {
	if !s.isPG {
		return q
	}
	n := 0
	inStr := false
	var sb strings.Builder
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c == '\'' {
			inStr = !inStr
		}
		if c == '?' && !inStr {
			n++
			sb.WriteString(fmt.Sprintf("$%d", n))
		} else {
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

type scanner interface {
	Scan(dest ...any) error
}
