//go:build integration

package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
	mysqlrepo "github.com/lathief/AlurJet/internal/repositories/mysql"
	"github.com/lathief/AlurJet/migrations"
)

func TestFlowRepository_CRUD(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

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
	if err := mysqlrepo.RunMigrationsOnDB(db, migrations.FS); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	repo := mysqlrepo.NewFlowRepository(db)

	f1 := &domain.Flow{
		Slug:                   "order-to-api",
		Name:                   "Order to API",
		DefinitionYAML:         "apiVersion: alurjet/v1\n",
		CompiledDefinitionJSON: `{"slug":"order-to-api"}`,
	}
	if err := repo.Create(ctx, f1); err != nil {
		t.Fatalf("Create f1: %v", err)
	}
	if f1.ID == 0 || f1.CreatedAt.IsZero() || f1.UpdatedAt.IsZero() {
		t.Fatalf("expected populated ID and timestamps: %+v", f1)
	}

	// Duplicate slug rejected
	dup := &domain.Flow{
		Slug:                   "order-to-api",
		Name:                   "Dup",
		DefinitionYAML:         "yaml",
		CompiledDefinitionJSON: "{}",
	}
	if err := repo.Create(ctx, dup); !errors.Is(err, domain.ErrFlowSlugConflict) {
		t.Fatalf("expected ErrFlowSlugConflict, got %v", err)
	}

	// Second flow created slightly later to verify DESC ordering
	time.Sleep(10 * time.Millisecond)
	f2 := &domain.Flow{
		Slug:                   "invoice-sync",
		Name:                   "Invoice Sync",
		DefinitionYAML:         "apiVersion: alurjet/v1\n",
		CompiledDefinitionJSON: `{"slug":"invoice-sync"}`,
	}
	if err := repo.Create(ctx, f2); err != nil {
		t.Fatalf("Create f2: %v", err)
	}

	// List pagination & order (created_at DESC, id DESC)
	listRes, err := repo.List(ctx, 1, 1)
	if err != nil {
		t.Fatalf("List page 1: %v", err)
	}
	if listRes.Total != 2 || len(listRes.Items) != 1 || listRes.Items[0].Slug != "invoice-sync" {
		t.Fatalf("unexpected page 1 result: %+v", listRes)
	}

	// GetBySlug found & case-sensitive not found
	got, err := repo.GetBySlug(ctx, "order-to-api")
	if err != nil || got.Name != "Order to API" {
		t.Fatalf("GetBySlug mismatch: got=%+v err=%v", got, err)
	}
	if _, err := repo.GetBySlug(ctx, "Order-To-Api"); !errors.Is(err, domain.ErrFlowNotFound) {
		t.Fatalf("expected case-sensitive ErrFlowNotFound, got %v", err)
	}

	// UpdateBySlug updates definition and updated_at
	time.Sleep(10 * time.Millisecond)
	upd := &domain.Flow{
		Slug:                   "order-to-api",
		Name:                   "Order to API v2",
		DefinitionYAML:         "apiVersion: alurjet/v1\n# v2\n",
		CompiledDefinitionJSON: `{"slug":"order-to-api","v":2}`,
	}
	if err := repo.UpdateBySlug(ctx, upd); err != nil {
		t.Fatalf("UpdateBySlug: %v", err)
	}
	if upd.ID != f1.ID || !upd.UpdatedAt.After(f1.UpdatedAt) {
		t.Fatalf("expected same ID and newer UpdatedAt: old=%v new=%v", f1.UpdatedAt, upd.UpdatedAt)
	}

	// Update missing slug -> ErrFlowNotFound
	missing := &domain.Flow{Slug: "no-such-flow", Name: "X", DefinitionYAML: "y", CompiledDefinitionJSON: "{}"}
	if err := repo.UpdateBySlug(ctx, missing); !errors.Is(err, domain.ErrFlowNotFound) {
		t.Fatalf("expected ErrFlowNotFound on update, got %v", err)
	}
}
