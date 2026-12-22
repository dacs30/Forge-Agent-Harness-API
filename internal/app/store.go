package app

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"haas/internal/adapters/storage"
	"haas/internal/adapters/storage/memory"
	"haas/internal/adapters/storage/sqlstore"
	"haas/internal/platform/config"
)

// openStore returns a Store backed by the database URL in cfg, or the in-memory
// store when HAAS_DB_URL is not set.
func openStore(cfg *config.Config, logger *slog.Logger) (storage.Store, error) {
	if cfg.DBURL == "" {
		if cfg.DeploymentID == "" {
			cfg.DeploymentID = uuid.NewString()
		}
		logger.Info("using in-memory store (set HAAS_DB_URL for persistence)")
		return memory.New(cfg.IdleTimeout, cfg.MaxLifetime), nil

	}

	var driver, dsn string
	if strings.HasPrefix(cfg.DBURL, "postgres://") || strings.HasPrefix(cfg.DBURL, "postgresql://") {
		driver = "pgx"
		dsn = cfg.DBURL
		// Never log the URL: it can hold a password, also as a query parameter.
		pg, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, errors.New("HAAS_DB_URL is not a valid PostgreSQL URL")
		}
		logger.Info("using PostgreSQL store", "host", pg.Host, "database", pg.Database)
	} else {
		driver = "sqlite"
		dsn = strings.TrimPrefix(cfg.DBURL, "sqlite://")
		logger.Info("using SQLite store", "path", dsn)
	}

	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping database: %w", err)
	}

	s, err := sqlstore.New(db, driver, cfg.IdleTimeout, cfg.MaxLifetime)
	if err == nil && cfg.DeploymentID == "" {
		cfg.DeploymentID, err = s.DefaultDeploymentID()
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}
