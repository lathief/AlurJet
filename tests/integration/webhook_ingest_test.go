//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
	mysqlrepo "github.com/lathief/AlurJet/internal/repositories/mysql"
	"github.com/lathief/AlurJet/internal/usecases"
	"github.com/lathief/AlurJet/migrations"
)

func resetAndMigrate(t *testing.T, db *sql.DB) {
	t.Helper()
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
}

func TestWebhookIngest_DedupQuotaAndConcurrency(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := &domain.Flow{
		Slug:                   "order-to-api",
		Name:                   "Order to API",
		DefinitionYAML:         "apiVersion: alurjet/v1\n",
		CompiledDefinitionJSON: `{"slug":"order-to-api","http":{"method":"POST","url":"http://mock-api:8081/orders","origin":"http://mock-api:8081","timeout_ms":5000},"retry":{"max_attempts":3,"initial_delay_ms":2000}}`,
	}
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("seed flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	uc := usecases.NewWebhookUsecase(execRepo, 2)

	payload := []byte(`{"order_id":"ORD-1","total":9007199254740993}`)

	// 1. Fresh ingest creates pending execution with MySQL available_at <= UTC_TIMESTAMP(3).
	res1, err := uc.IngestWebhook(ctx, "order-to-api", "Order-1", payload)
	if err != nil {
		t.Fatalf("ingest 1: %v", err)
	}
	if res1.Deduplicated || res1.Status != domain.StatusPending || len(res1.ExecutionID) != 36 {
		t.Fatalf("unexpected ingest 1 result: %+v", res1)
	}

	var readyCount int
	var outboundKey string
	if err := db.QueryRowContext(ctx, `
		SELECT COUNT(*), MAX(outbound_idempotency_key)
		FROM executions
		WHERE public_id = ? AND status = 'pending' AND available_at <= UTC_TIMESTAMP(3)`,
		res1.ExecutionID,
	).Scan(&readyCount, &outboundKey); err != nil {
		t.Fatalf("verify claimable execution: %v", err)
	}
	if readyCount != 1 || outboundKey != res1.ExecutionID {
		t.Fatalf("expected immediately claimable execution with outbound key=%q, got count=%d key=%q", res1.ExecutionID, readyCount, outboundKey)
	}

	// 2. Identical event_id + bytes returns same ID and derived retry_scheduled when attempts > 0.
	if _, err := db.ExecContext(ctx, `UPDATE executions SET attempts = 1 WHERE public_id = ?`, res1.ExecutionID); err != nil {
		t.Fatalf("simulate retry_scheduled state: %v", err)
	}
	resDedup, err := uc.IngestWebhook(ctx, "order-to-api", "Order-1", payload)
	if err != nil {
		t.Fatalf("ingest dedup: %v", err)
	}
	if !resDedup.Deduplicated || resDedup.ExecutionID != res1.ExecutionID || resDedup.Status != domain.StatusRetryScheduled {
		t.Fatalf("expected deduplicated retry_scheduled with same ID, got %+v", resDedup)
	}

	// 3. Same event_id with different whitespace -> 409 EVENT_ID_CONFLICT.
	_, err = uc.IngestWebhook(ctx, "order-to-api", "Order-1", append(append([]byte(nil), payload...), ' '))
	var appErr *domain.AppError
	if !errors.As(err, &appErr) || appErr.Code != domain.CodeEventIDConflict {
		t.Fatalf("expected EVENT_ID_CONFLICT, got %v", err)
	}

	// 4. Case-sensitive event_id ("order-1" != "Order-1") creates second execution (fills quota of 2).
	res2, err := uc.IngestWebhook(ctx, "order-to-api", "order-1", payload)
	if err != nil {
		t.Fatalf("ingest case-sensitive event_id: %v", err)
	}
	if res2.Deduplicated || res2.ExecutionID == res1.ExecutionID {
		t.Fatalf("expected distinct execution for lowercase event_id, got %+v", res2)
	}

	// 5. Quota full (2 active): new event -> 429, committed dedup -> still 202!
	_, err = uc.IngestWebhook(ctx, "order-to-api", "order-3", payload)
	if !errors.As(err, &appErr) || appErr.Code != domain.CodeFlowCapacityExceeded {
		t.Fatalf("expected FLOW_CAPACITY_EXCEEDED, got %v", err)
	}
	resDedupFull, err := uc.IngestWebhook(ctx, "order-to-api", "order-1", payload)
	if err != nil || !resDedupFull.Deduplicated || resDedupFull.ExecutionID != res2.ExecutionID {
		t.Fatalf("expected dedup to still succeed when quota full: res=%+v err=%v", resDedupFull, err)
	}

	// 6. Terminal status frees quota slot, then 8 concurrent identical ingests produce exactly 1 row.
	if _, err := db.ExecContext(ctx, `UPDATE executions SET status = 'succeeded' WHERE public_id = ?`, res1.ExecutionID); err != nil {
		t.Fatalf("mark terminal: %v", err)
	}

	const goroutines = 8
	startCh := make(chan struct{})
	ids := make([]string, goroutines)
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		i := i
		go func() {
			defer wg.Done()
			<-startCh
			r, e := uc.IngestWebhook(ctx, "order-to-api", "concurrent-evt", payload)
			if e != nil {
				errs[i] = e
				return
			}
			ids[i] = r.ExecutionID
		}()
	}
	close(startCh)
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Fatalf("goroutine %d failed: %v", i, e)
		}
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("goroutine %d got mismatched execution_id %q (want %q)", i, ids[i], ids[0])
		}
	}

	var rowCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE event_id = 'concurrent-evt'`).Scan(&rowCount); err != nil {
		t.Fatalf("count concurrent rows: %v", err)
	}
	if rowCount != 1 {
		t.Fatalf("expected exactly 1 row for concurrent ingest, got %d", rowCount)
	}
}
