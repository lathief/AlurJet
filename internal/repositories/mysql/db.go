package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/lathief/AlurJet/internal/config"
	"github.com/lathief/AlurJet/internal/domain"
)

const defaultConnMaxLifetime = 5 * time.Minute

// BuildDSN constructs a MySQL DSN with UTC timestamps and explicit READ COMMITTED isolation.
func BuildDSN(cfg config.MySQLConfig, multiStatements bool) string {
	c := mysqldriver.NewConfig()
	c.User = cfg.User
	c.Passwd = cfg.Password
	c.Net = "tcp"
	c.Addr = net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	c.DBName = cfg.Database
	c.ParseTime = true
	c.Loc = time.UTC
	c.MultiStatements = multiStatements
	c.Params = map[string]string{
		"transaction_isolation": "'READ-COMMITTED'",
	}
	return c.FormatDSN()
}

// Open initializes a pooled MySQL connection and verifies initial connectivity.
func Open(ctx context.Context, cfg config.MySQLConfig) (*sql.DB, error) {
	db, err := sql.Open("mysql", BuildDSN(cfg, false))
	if err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}

	db.SetMaxOpenConns(cfg.MaxOpenConns)
	maxIdle := cfg.MaxOpenConns / 2
	if maxIdle < 1 {
		maxIdle = 1
	}
	db.SetMaxIdleConns(maxIdle)
	db.SetConnMaxLifetime(defaultConnMaxLifetime)

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping mysql: %w", err)
	}
	return db, nil
}

// HealthRepository checks MySQL reachability and ensures schema_migrations is present and clean.
type HealthRepository struct {
	db *sql.DB
}

// NewHealthRepository constructs a HealthRepository backed by sql.DB.
func NewHealthRepository(db *sql.DB) *HealthRepository {
	return &HealthRepository{db: db}
}

// CheckHealth verifies DB reachability and confirms golang-migrate did not leave a dirty schema.
func (r *HealthRepository) CheckHealth(ctx context.Context) error {
	if err := r.db.PingContext(ctx); err != nil {
		return fmt.Errorf("%w: %v", domain.ErrDatabaseUnavailable, err)
	}

	var version uint64
	var dirty bool
	err := r.db.QueryRowContext(ctx, "SELECT version, dirty FROM schema_migrations LIMIT 1").Scan(&version, &dirty)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: no applied migration version", domain.ErrMigrationDirty)
		}
		return fmt.Errorf("%w: %v", domain.ErrMigrationDirty, err)
	}
	if dirty {
		return fmt.Errorf("%w: version %d is dirty", domain.ErrMigrationDirty, version)
	}
	return nil
}
