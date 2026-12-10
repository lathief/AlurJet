//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/lathief/AlurJet/internal/domain"
	mysqlrepo "github.com/lathief/AlurJet/internal/repositories/mysql"
	"github.com/lathief/AlurJet/migrations"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ALURJET_TEST_MYSQL_DSN"))
	if dsn == "" {
		t.Skip("ALURJET_TEST_MYSQL_DSN is not set")
	}
	if !strings.Contains(dsn, "multiStatements=true") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn += sep + "multiStatements=true"
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("ping test db: %v", err)
	}
	return db
}

func TestMigrationsAndDDLConstraints(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	// Clean slate
	for _, stmt := range []string{
		"DROP TABLE IF EXISTS execution_attempts",
		"DROP TABLE IF EXISTS executions",
		"DROP TABLE IF EXISTS flows",
		"DROP TABLE IF EXISTS schema_migrations",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("cleanup %q: %v", stmt, err)
		}
	}

	// First run succeeds
	if err := mysqlrepo.RunMigrationsOnDB(db, migrations.FS); err != nil {
		t.Fatalf("first migration failed: %v", err)
	}
	// Second run is a no-op
	if err := mysqlrepo.RunMigrationsOnDB(db, migrations.FS); err != nil {
		t.Fatalf("second migration (no-op) failed: %v", err)
	}

	// Health check succeeds on clean migrated schema
	healthRepo := mysqlrepo.NewHealthRepository(db)
	if err := healthRepo.CheckHealth(ctx); err != nil {
		t.Fatalf("expected healthy schema, got %v", err)
	}

	// Insert flow
	res, err := db.ExecContext(ctx,
		`INSERT INTO flows (slug, name, definition_yaml, compiled_definition_json) VALUES (?, ?, ?, ?)`,
		"order-to-api", "Order to API", "apiVersion: alurjet/v1", "{}",
	)
	if err != nil {
		t.Fatalf("insert flow: %v", err)
	}
	flowID, _ := res.LastInsertId()

	// Case-sensitive event_id: "Order-1" and "order-1" must both succeed
	for i, evID := range []string{"Order-1", "order-1"} {
		pubID := "00000000-0000-4000-8000-00000000000" + string(rune('1'+i))
		_, err = db.ExecContext(ctx, `
			INSERT INTO executions (
				public_id, flow_id, event_id, payload_json, payload_hash,
				flow_snapshot, outbound_idempotency_key, status, available_at
			) VALUES (?, ?, ?, '{}', REPEAT('a', 64), '{}', ?, 'pending', UTC_TIMESTAMP(3))`,
			pubID, flowID, evID, pubID,
		)
		if err != nil {
			t.Fatalf("insert event_id %q failed: %v", evID, err)
		}
	}

	// Duplicate exact "Order-1" must fail with 1062
	_, err = db.ExecContext(ctx, `
		INSERT INTO executions (
			public_id, flow_id, event_id, payload_json, payload_hash,
			flow_snapshot, outbound_idempotency_key, status, available_at
		) VALUES ('00000000-0000-4000-8000-000000000003', ?, 'Order-1', '{}', REPEAT('a', 64), '{}', 'k3', 'pending', UTC_TIMESTAMP(3))`,
		flowID,
	)
	var myErr *mysqldriver.MySQLError
	if !errors.As(err, &myErr) || myErr.Number != 1062 {
		t.Fatalf("expected MySQL 1062 duplicate key, got %v", err)
	}

	// Invalid stored status ("retry_scheduled") must fail CHECK constraint 3819 (ADR-007)
	_, err = db.ExecContext(ctx, `
		INSERT INTO executions (
			public_id, flow_id, event_id, payload_json, payload_hash,
			flow_snapshot, outbound_idempotency_key, status, available_at
		) VALUES ('00000000-0000-4000-8000-000000000004', ?, 'Order-2', '{}', REPEAT('a', 64), '{}', 'k4', 'retry_scheduled', UTC_TIMESTAMP(3))`,
		flowID,
	)
	if !errors.As(err, &myErr) || myErr.Number != 3819 {
		t.Fatalf("expected MySQL 3819 check constraint error, got %v", err)
	}

	// Dirty migration state must fail health check
	if _, err := db.ExecContext(ctx, "UPDATE schema_migrations SET dirty = 1"); err != nil {
		t.Fatalf("mark dirty: %v", err)
	}
	if err := healthRepo.CheckHealth(ctx); !errors.Is(err, domain.ErrMigrationDirty) {
		t.Fatalf("expected ErrMigrationDirty on dirty schema, got %v", err)
	}
}
