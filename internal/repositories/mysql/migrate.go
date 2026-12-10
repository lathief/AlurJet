package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migmysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"github.com/lathief/AlurJet/internal/config"
)

// RunMigrations applies embedded SQL migrations to the configured MySQL database.
// Re-running when already up-to-date is a no-op and returns nil.
func RunMigrations(ctx context.Context, cfg config.MySQLConfig, migrationsFS fs.FS) error {
	db, err := sql.Open("mysql", BuildDSN(cfg, true))
	if err != nil {
		return errors.New("failed to initialize migration database handle")
	}
	defer func() { _ = db.Close() }()

	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		return fmt.Errorf("migration database unreachable (%s:%d/%s)", cfg.Host, cfg.Port, cfg.Database)
	}

	return RunMigrationsOnDB(db, migrationsFS)
}

// RunMigrationsOnDB applies embedded SQL migrations using an existing multiStatements-enabled sql.DB.
func RunMigrationsOnDB(db *sql.DB, migrationsFS fs.FS) error {
	srcDriver, err := iofs.New(migrationsFS, ".")
	if err != nil {
		return fmt.Errorf("load embedded migrations: %w", err)
	}

	dbDriver, err := migmysql.WithInstance(db, &migmysql.Config{})
	if err != nil {
		return fmt.Errorf("init mysql migration driver: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", srcDriver, "mysql", dbDriver)
	if err != nil {
		return fmt.Errorf("init migrator: %w", err)
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}
