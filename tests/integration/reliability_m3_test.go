//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	httpconnector "github.com/lathief/AlurJet/internal/connectors/http"
	"github.com/lathief/AlurJet/internal/controllers"
	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
	"github.com/lathief/AlurJet/internal/metrics"
	mysqlrepo "github.com/lathief/AlurJet/internal/repositories/mysql"
	"github.com/lathief/AlurJet/internal/usecases"
	"github.com/lathief/AlurJet/internal/worker"
)

func compileCustomFlowYAML(t *testing.T, slug, targetURL, origin, timeout string, maxAttempts int) *domain.Flow {
	t.Helper()
	rawYAML := fmt.Sprintf(`apiVersion: alurjet/v1
kind: Flow
metadata:
  name: Test %s
  slug: %s
spec:
  trigger:
    type: webhook
  steps:
    - id: validate
      type: validate
      required: [order_id, total]
    - id: mapping
      type: transform
      fields:
        orderNumber: "$.order_id"
        amount: "$.total"
    - id: forward
      type: http
      method: POST
      url: "%s"
      timeout: %s
  retry:
    maxAttempts: %d
    initialDelay: 2s
`, slug, slug, targetURL, timeout, maxAttempts)

	compiled, compiledJSON, err := engine.Compile([]byte(rawYAML), engine.CompileOptions{
		AllowedOrigins:    []string{origin},
		DevPrivateOrigin:  origin,
		MaxFlowYAMLBytes:  65536,
		MaxAttemptTimeout: 15 * time.Second,
		LookupEnv:         func(string) (string, bool, error) { return "", false, nil },
	})
	if err != nil {
		t.Fatalf("compile flow %s: %v", slug, err)
	}
	return &domain.Flow{
		Slug:                   compiled.Slug,
		Name:                   compiled.Name,
		DefinitionYAML:         rawYAML,
		CompiledDefinitionJSON: compiledJSON,
	}
}

func makeTestWorker(db *sql.DB, origin, targetHost, srvHost string, dialOverride func(ctx context.Context, network, addr string) (net.Conn, error)) *worker.Runner {
	execRepo := mysqlrepo.NewExecutionRepository(db)
	baseDial := dialOverride
	if baseDial == nil {
		baseDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, srvHost)
		}
	}
	conn := httpconnector.New(httpconnector.Options{
		AllowedOrigins:         []string{origin},
		DevPrivateOrigin:       origin,
		MaxOutboundBytes:       1048576,
		MaxResponseHeaderBytes: 65536,
		LookupEnv:              func(string) (string, bool, error) { return "", false, nil },
		Resolver: staticResolver{
			ips: map[string][]net.IPAddr{targetHost: {{IP: net.ParseIP("172.20.0.20")}}},
		},
		BaseDialContext: baseDial,
	})
	proc := usecases.NewExecutionProcessor(execRepo, conn, 15*time.Second, func() float64 { return 0 })
	return worker.NewRunner(worker.Options{
		Logger:         slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Repo:           execRepo,
		Processor:      proc,
		Metrics:        metrics.New(),
		LeaseDuration:  60 * time.Second,
		RecoveryBatch:  50,
		RetentionDays:  14,
		RetentionBatch: 2,
		JitterFn:       func() float64 { return 0 },
	})
}

func TestM3Retries_408_429_5xx_Timeout_RetryAfterAndExhaustedDeadLetter(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	var failOnceHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/flaky-500":
			if failOnceHits.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/always-500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/always-408":
			w.WriteHeader(http.StatusRequestTimeout)
		case "/retry-429":
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/retry-503-cap":
			w.Header().Set("Retry-After", "99999")
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/slow-timeout":
			select {
			case <-time.After(800 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	srvURL, _ := url.Parse(srv.URL)
	targetHost := "retry-target.local"
	origin := "http://" + targetHost + ":" + srvURL.Port()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flows := []*domain.Flow{
		compileCustomFlowYAML(t, "m3-flaky-500", origin+"/flaky-500", origin, "5s", 3),
		compileCustomFlowYAML(t, "m3-always-500", origin+"/always-500", origin, "5s", 3),
		compileCustomFlowYAML(t, "m3-always-408", origin+"/always-408", origin, "5s", 2),
		compileCustomFlowYAML(t, "m3-retry-429", origin+"/retry-429", origin, "5s", 3),
		compileCustomFlowYAML(t, "m3-retry-503", origin+"/retry-503-cap", origin, "5s", 3),
		compileCustomFlowYAML(t, "m3-timeout", origin+"/slow-timeout", origin, "150ms", 2),
		compileCustomFlowYAML(t, "m3-transport", origin+"/flaky-500", origin, "5s", 2),
	}
	for _, f := range flows {
		if err := flowRepo.Create(ctx, f); err != nil {
			t.Fatalf("create flow %s: %v", f.Slug, err)
		}
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)
	runner := makeTestWorker(db, origin, targetHost, srvURL.Host, nil)
	payload := []byte(`{"order_id":"ORD-M3","total":100}`)

	forceDue := func(publicID string) {
		t.Helper()
		if _, err := db.ExecContext(ctx,
			`UPDATE executions SET available_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 SECOND) WHERE public_id = ?`,
			publicID,
		); err != nil {
			t.Fatalf("forceDue %s: %v", publicID, err)
		}
	}

	// 1. 500 -> 200 succeeds on attempt 2.
	ingFlaky, err := webhookUC.IngestWebhook(ctx, "m3-flaky-500", "evt-flaky", payload)
	if err != nil {
		t.Fatalf("ingest flaky: %v", err)
	}
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("attempt 1 flaky: worked=%v err=%v", worked, err)
	}
	forceDue(ingFlaky.ExecutionID)
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("attempt 2 flaky: worked=%v err=%v", worked, err)
	}
	detailFlaky, err := execRepo.GetExecutionDetail(ctx, ingFlaky.ExecutionID)
	if err != nil {
		t.Fatalf("detail flaky: %v", err)
	}
	if detailFlaky.Status != domain.StatusSucceeded || detailFlaky.Attempts != 2 || len(detailFlaky.AttemptHistory) != 2 {
		t.Fatalf("expected 500->200 succeeded in 2 attempts, got %+v", detailFlaky)
	}

	// 2. Always 500 exhausts maxAttempts=3 -> dead_letter with 3 attempt records.
	ingAlways500, err := webhookUC.IngestWebhook(ctx, "m3-always-500", "evt-always-500", payload)
	if err != nil {
		t.Fatalf("ingest always-500: %v", err)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			forceDue(ingAlways500.ExecutionID)
		}
		if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
			t.Fatalf("always-500 attempt %d: worked=%v err=%v", attempt, worked, err)
		}
	}
	detail500, err := execRepo.GetExecutionDetail(ctx, ingAlways500.ExecutionID)
	if err != nil {
		t.Fatalf("detail always-500: %v", err)
	}
	if detail500.Status != domain.StatusDeadLetter || detail500.Attempts != 3 || len(detail500.AttemptHistory) != 3 {
		t.Fatalf("expected always-500 dead_letter after 3 attempts, got %+v", detail500)
	}
	for i, att := range detail500.AttemptHistory {
		if att.HTTPStatus == nil || *att.HTTPStatus != 500 || att.ErrorCode == nil || *att.ErrorCode != domain.CodeTargetStatusRetryable {
			t.Fatalf("attempt %d unexpected: %+v", i+1, att)
		}
	}

	// 3. Always 408 retries and exhausts maxAttempts=2 -> dead_letter.
	ing408, err := webhookUC.IngestWebhook(ctx, "m3-always-408", "evt-408", payload)
	if err != nil {
		t.Fatalf("ingest 408: %v", err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 {
			forceDue(ing408.ExecutionID)
		}
		if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
			t.Fatalf("408 attempt %d: worked=%v err=%v", attempt, worked, err)
		}
	}
	detail408, err := execRepo.GetExecutionDetail(ctx, ing408.ExecutionID)
	if err != nil || detail408.Status != domain.StatusDeadLetter || detail408.Attempts != 2 {
		t.Fatalf("expected 408 dead_letter in 2 attempts, got %+v err=%v", detail408, err)
	}

	// 4. 429 with Retry-After: 5 schedules available_at ~5s after updated_at.
	ing429, err := webhookUC.IngestWebhook(ctx, "m3-retry-429", "evt-429", payload)
	if err != nil {
		t.Fatalf("ingest 429: %v", err)
	}
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("429 attempt 1: worked=%v err=%v", worked, err)
	}
	var delay429Sec int64
	if err := db.QueryRowContext(ctx,
		`SELECT TIMESTAMPDIFF(SECOND, updated_at, available_at) FROM executions WHERE public_id = ?`,
		ing429.ExecutionID,
	).Scan(&delay429Sec); err != nil {
		t.Fatalf("query 429 delay: %v", err)
	}
	if delay429Sec != 5 {
		t.Fatalf("expected Retry-After delay 5s for 429, got %ds", delay429Sec)
	}

	// 5. 503 with Retry-After: 99999 caps delay at 60s (ADR-009).
	ing503, err := webhookUC.IngestWebhook(ctx, "m3-retry-503", "evt-503", payload)
	if err != nil {
		t.Fatalf("ingest 503: %v", err)
	}
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("503 attempt 1: worked=%v err=%v", worked, err)
	}
	var delay503Sec int64
	if err := db.QueryRowContext(ctx,
		`SELECT TIMESTAMPDIFF(SECOND, updated_at, available_at) FROM executions WHERE public_id = ?`,
		ing503.ExecutionID,
	).Scan(&delay503Sec); err != nil {
		t.Fatalf("query 503 delay: %v", err)
	}
	if delay503Sec != 60 {
		t.Fatalf("expected capped Retry-After delay 60s for 503, got %ds", delay503Sec)
	}

	// 6. Step timeout retries and exhausts to dead_letter with TARGET_TIMEOUT and NULL http_status.
	ingTimeout, err := webhookUC.IngestWebhook(ctx, "m3-timeout", "evt-timeout", payload)
	if err != nil {
		t.Fatalf("ingest timeout: %v", err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 {
			forceDue(ingTimeout.ExecutionID)
		}
		if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
			t.Fatalf("timeout attempt %d: worked=%v err=%v", attempt, worked, err)
		}
	}
	detailTO, err := execRepo.GetExecutionDetail(ctx, ingTimeout.ExecutionID)
	if err != nil || detailTO.Status != domain.StatusDeadLetter || detailTO.Attempts != 2 {
		t.Fatalf("expected timeout dead_letter in 2 attempts, got %+v err=%v", detailTO, err)
	}
	if detailTO.AttemptHistory[0].HTTPStatus != nil || detailTO.AttemptHistory[0].ErrorCode == nil || *detailTO.AttemptHistory[0].ErrorCode != domain.CodeTargetTimeout {
		t.Fatalf("expected TARGET_TIMEOUT with nil http_status, got %+v", detailTO.AttemptHistory[0])
	}

	// 7. Transient transport failure retries and exhausts to dead_letter with TRANSPORT_ERROR.
	transportRunner := makeTestWorker(db, origin, targetHost, srvURL.Host, func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})
	ingTrans, err := webhookUC.IngestWebhook(ctx, "m3-transport", "evt-transport", payload)
	if err != nil {
		t.Fatalf("ingest transport: %v", err)
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if attempt > 1 {
			forceDue(ingTrans.ExecutionID)
		}
		if worked, err := transportRunner.ClaimAndProcessOne(ctx); err != nil || !worked {
			t.Fatalf("transport attempt %d: worked=%v err=%v", attempt, worked, err)
		}
	}
	detailTrans, err := execRepo.GetExecutionDetail(ctx, ingTrans.ExecutionID)
	if err != nil || detailTrans.Status != domain.StatusDeadLetter || detailTrans.Attempts != 2 {
		t.Fatalf("expected transport dead_letter in 2 attempts, got %+v err=%v", detailTrans, err)
	}
	if detailTrans.AttemptHistory[0].HTTPStatus != nil || detailTrans.AttemptHistory[0].ErrorCode == nil || *detailTrans.AttemptHistory[0].ErrorCode != domain.CodeTransportError {
		t.Fatalf("expected TRANSPORT_ERROR with nil http_status, got %+v", detailTrans.AttemptHistory[0])
	}
}

func TestM3ClaimRollback_FailedAttemptInsertLeavesExecutionClaimable(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := compileTestFlowYAML(t, "rollback-flow", "http://mock-api:8081/orders", "http://mock-api:8081", false)
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("create flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)
	ing, err := webhookUC.IngestWebhook(ctx, flow.Slug, "evt-rollback", []byte(`{"order_id":"ORD-RB","total":1,"rate":1}`))
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}

	var execID uint64
	if err := db.QueryRowContext(ctx, `SELECT id FROM executions WHERE public_id = ?`, ing.ExecutionID).Scan(&execID); err != nil {
		t.Fatalf("read exec id: %v", err)
	}

	// Pre-insert a conflicting attempt_no=1 row so ClaimNext fails on INSERT INTO execution_attempts AFTER updating executions.
	conflictTok, _ := domain.NewUUIDv4()
	if _, err := db.ExecContext(ctx, `
		INSERT INTO execution_attempts (execution_id, attempt_no, lease_token, status, started_at)
		VALUES (?, 1, ?, 'failed', UTC_TIMESTAMP(3))`,
		execID, conflictTok,
	); err != nil {
		t.Fatalf("seed conflicting attempt: %v", err)
	}

	tok1, _ := domain.NewUUIDv4()
	claimed, err := execRepo.ClaimNext(ctx, tok1, 60*time.Second)
	if err == nil || claimed != nil {
		t.Fatalf("expected ClaimNext to fail due to attempt_no conflict, got claimed=%+v err=%v", claimed, err)
	}

	// Verify executions row rolled back cleanly: still pending, attempts=0, no lease.
	var status string
	var attempts uint16
	var leaseTok sql.NullString
	var leaseUntil sql.NullTime
	if err := db.QueryRowContext(ctx,
		`SELECT status, attempts, lease_token, lease_until FROM executions WHERE id = ?`,
		execID,
	).Scan(&status, &attempts, &leaseTok, &leaseUntil); err != nil {
		t.Fatalf("query rolled-back execution: %v", err)
	}
	if status != domain.StatusPending || attempts != 0 || leaseTok.Valid || leaseUntil.Valid {
		t.Fatalf("claim rollback left dirty state: status=%s attempts=%d leaseTok=%v leaseUntil=%v", status, attempts, leaseTok, leaseUntil)
	}

	// Remove artificial conflict and verify execution is immediately claimable with attempt 1.
	if _, err := db.ExecContext(ctx, `DELETE FROM execution_attempts WHERE execution_id = ?`, execID); err != nil {
		t.Fatalf("remove conflict: %v", err)
	}
	tok2, _ := domain.NewUUIDv4()
	claimed2, err := execRepo.ClaimNext(ctx, tok2, 60*time.Second)
	if err != nil || claimed2 == nil || claimed2.ID != execID || claimed2.AttemptNo != 1 {
		t.Fatalf("expected clean claim after rollback, got claimed=%+v err=%v", claimed2, err)
	}
}

func TestM3LeaseExpiry_ExactBoundaryAndLockWaitPastExpiry(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := compileTestFlowYAML(t, "lease-boundary-flow", "http://mock-api:8081/orders", "http://mock-api:8081", false)
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("create flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)

	// Subtest A: Exact expiry boundary (lease_until == db_now) must be rejected by strict `lease_until > db_now` guard.
	t.Run("exact boundary lease_until == db_now rejected", func(t *testing.T) {
		ing, err := webhookUC.IngestWebhook(ctx, flow.Slug, "evt-exact-boundary", []byte(`{"order_id":"B1","total":1,"rate":1}`))
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		tok, _ := domain.NewUUIDv4()
		claimed, err := execRepo.ClaimNext(ctx, tok, 60*time.Second)
		if err != nil || claimed == nil {
			t.Fatalf("claim: %+v err=%v", claimed, err)
		}

		// Verify strict boundary predicate directly on the claimed row inside a transaction where db_now == lease_until.
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()

		var exactNow time.Time
		if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&exactNow); err != nil {
			t.Fatalf("read exactNow: %v", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE executions SET lease_until = ? WHERE id = ?`, exactNow, claimed.ID); err != nil {
			t.Fatalf("set exact lease_until: %v", err)
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE executions
			SET status = 'succeeded', lease_token = NULL, lease_until = NULL, updated_at = ?
			WHERE id = ? AND status = 'running' AND lease_token = ? AND lease_until > ?`,
			exactNow, claimed.ID, claimed.LeaseToken, exactNow,
		)
		if err != nil {
			t.Fatalf("exact guard update: %v", err)
		}
		if n, _ := res.RowsAffected(); n != 0 {
			t.Fatalf("expected 0 rows affected when lease_until == db_now, got %d", n)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit exact boundary setup: %v", err)
		}

		// Now Finalize on the committed row (where db_now >= lease_until) must return ErrLostLease.
		st200 := uint16(200)
		err = execRepo.Finalize(ctx, domain.FinalizeExecutionParams{
			ExecutionID:   claimed.ID,
			AttemptNo:     claimed.AttemptNo,
			LeaseToken:    claimed.LeaseToken,
			NextStatus:    domain.StatusSucceeded,
			AttemptStatus: domain.AttemptStatusSucceeded,
			HTTPStatus:    &st200,
		})
		if !errors.Is(err, domain.ErrLostLease) {
			t.Fatalf("expected ErrLostLease at/after exact boundary for %s, got %v", ing.ExecutionID, err)
		}
	})

	// Subtest B: Lock wait past expiry — Finalize blocks on FOR UPDATE while lease is valid,
	// then acquires lock after MySQL clock passes lease_until and MUST reject with ErrLostLease.
	t.Run("lock wait past expiry rejected after lock acquisition", func(t *testing.T) {
		ing, err := webhookUC.IngestWebhook(ctx, flow.Slug, "evt-lock-wait", []byte(`{"order_id":"B2","total":2,"rate":1}`))
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		tok, _ := domain.NewUUIDv4()
		claimed, err := execRepo.ClaimNext(ctx, tok, 60*time.Second)
		if err != nil || claimed == nil {
			t.Fatalf("claim: %+v err=%v", claimed, err)
		}

		// Set a short future lease (400ms from MySQL clock) so lease is still valid when Finalize starts waiting.
		if _, err := db.ExecContext(ctx,
			`UPDATE executions SET lease_until = DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 400000 MICROSECOND) WHERE id = ?`,
			claimed.ID,
		); err != nil {
			t.Fatalf("set short lease: %v", err)
		}

		// Hold an exclusive InnoDB row lock on the execution row.
		txHold, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin txHold: %v", err)
		}
		defer func() { _ = txHold.Rollback() }()

		var lockedID uint64
		if err := txHold.QueryRowContext(ctx, `SELECT id FROM executions WHERE id = ? FOR UPDATE`, claimed.ID).Scan(&lockedID); err != nil {
			t.Fatalf("acquire blocker lock: %v", err)
		}

		finStarted := make(chan struct{})
		finErrCh := make(chan error, 1)
		go func() {
			close(finStarted)
			st200 := uint16(200)
			finErrCh <- execRepo.Finalize(ctx, domain.FinalizeExecutionParams{
				ExecutionID:   claimed.ID,
				AttemptNo:     claimed.AttemptNo,
				LeaseToken:    claimed.LeaseToken,
				NextStatus:    domain.StatusSucceeded,
				AttemptStatus: domain.AttemptStatusSucceeded,
				HTTPStatus:    &st200,
			})
		}()
		<-finStarted

		// Poll MySQL clock (not app clock) until lease_until <= UTC_TIMESTAMP(3) while txHold still blocks Finalize.
		deadline := time.Now().Add(5 * time.Second)
		for {
			var expired int
			if err := db.QueryRowContext(ctx,
				`SELECT (UTC_TIMESTAMP(3) >= lease_until) FROM executions WHERE id = ?`,
				claimed.ID,
			).Scan(&expired); err != nil {
				t.Fatalf("poll mysql expiry: %v", err)
			}
			if expired == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for MySQL clock to pass lease_until")
			}
			time.Sleep(25 * time.Millisecond)
		}

		// Release the row lock so Finalize proceeds to read db_now AFTER lock acquisition.
		if err := txHold.Rollback(); err != nil {
			t.Fatalf("rollback txHold: %v", err)
		}

		select {
		case finErr := <-finErrCh:
			if !errors.Is(finErr, domain.ErrLostLease) {
				t.Fatalf("expected ErrLostLease after lock wait past expiry for %s, got %v", ing.ExecutionID, finErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("Finalize did not complete after releasing blocker lock")
		}

		// Execution and attempt must remain untouched ('running').
		var execSt, attSt string
		if err := db.QueryRowContext(ctx, `SELECT status FROM executions WHERE id = ?`, claimed.ID).Scan(&execSt); err != nil {
			t.Fatalf("read exec status: %v", err)
		}
		if err := db.QueryRowContext(ctx, `SELECT status FROM execution_attempts WHERE execution_id = ? AND attempt_no = ?`, claimed.ID, claimed.AttemptNo).Scan(&attSt); err != nil {
			t.Fatalf("read attempt status: %v", err)
		}
		if execSt != domain.StatusRunning || attSt != domain.AttemptStatusRunning {
			t.Fatalf("expected running/running unchanged after ErrLostLease, got %s/%s", execSt, attSt)
		}
	})
}

func TestM3Recovery_CrashOnFinalAttemptAndConcurrentRecoveryWorkers(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flowTwo := compileCustomFlowYAML(t, "rec-two", "http://mock-api:8081/orders", "http://mock-api:8081", "5s", 2)
	flowThree := compileCustomFlowYAML(t, "rec-three", "http://mock-api:8081/orders", "http://mock-api:8081", "5s", 3)
	if err := flowRepo.Create(ctx, flowTwo); err != nil {
		t.Fatalf("create flowTwo: %v", err)
	}
	if err := flowRepo.Create(ctx, flowThree); err != nil {
		t.Fatalf("create flowThree: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)
	payload := []byte(`{"order_id":"REC","total":10}`)

	// 1. Seed one execution crashing on its FINAL attempt (attempt 2 of 2).
	ingFinal, err := webhookUC.IngestWebhook(ctx, flowTwo.Slug, "evt-final-crash", payload)
	if err != nil {
		t.Fatalf("ingest final: %v", err)
	}
	// Claim attempt 1, fail retryable -> pending(attempts=1), make due, claim attempt 2 -> running(attempts=2), then expire lease!
	tok1, _ := domain.NewUUIDv4()
	c1, err := execRepo.ClaimNext(ctx, tok1, 60*time.Second)
	if err != nil || c1 == nil {
		t.Fatalf("claim 1: %v", err)
	}
	if err := execRepo.Finalize(ctx, domain.FinalizeExecutionParams{
		ExecutionID:   c1.ID,
		AttemptNo:     1,
		LeaseToken:    c1.LeaseToken,
		NextStatus:    domain.StatusPending,
		AttemptStatus: domain.AttemptStatusFailed,
		ErrorCode:     domain.CodeTargetStatusRetryable,
		LastError:     "TARGET_STATUS_RETRYABLE: 500",
	}); err != nil {
		t.Fatalf("finalize 1: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE executions SET available_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 SECOND) WHERE id = ?`, c1.ID); err != nil {
		t.Fatalf("make due: %v", err)
	}
	tok2, _ := domain.NewUUIDv4()
	c2, err := execRepo.ClaimNext(ctx, tok2, 60*time.Second)
	if err != nil || c2 == nil || c2.AttemptNo != 2 {
		t.Fatalf("claim 2: %+v err=%v", c2, err)
	}

	// 2. Seed 12 executions crashing on attempt 1 of 3.
	const retryableCount = 12
	for i := 0; i < retryableCount; i++ {
		if _, err := webhookUC.IngestWebhook(ctx, flowThree.Slug, fmt.Sprintf("evt-rec-%02d", i), payload); err != nil {
			t.Fatalf("ingest rec %d: %v", i, err)
		}
		tok, _ := domain.NewUUIDv4()
		if c, err := execRepo.ClaimNext(ctx, tok, 60*time.Second); err != nil || c == nil {
			t.Fatalf("claim rec %d: %+v err=%v", i, c, err)
		}
	}

	// Expire all 13 running leases using MySQL clock.
	if _, err := db.ExecContext(ctx, `UPDATE executions SET lease_until = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 5 SECOND) WHERE status = 'running'`); err != nil {
		t.Fatalf("expire all leases: %v", err)
	}

	// 3. Launch 4 concurrent recovery workers simultaneously behind a start barrier.
	const workers = 4
	startCh := make(chan struct{})
	var (
		mu          sync.Mutex
		recoveredBy = make(map[uint64]domain.RecoveredExecution)
		wg          sync.WaitGroup
	)
	decide := func(snapshotJSON string, attempts uint16) (string, time.Duration, string) {
		return usecases.DecideRecoveryNext(snapshotJSON, attempts, func() float64 { return 0 })
	}

	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			<-startCh
			recs, recErr := execRepo.RecoverExpired(ctx, 50, decide)
			if recErr != nil {
				t.Errorf("concurrent RecoverExpired error: %v", recErr)
				return
			}
			mu.Lock()
			for _, rec := range recs {
				if _, dup := recoveredBy[rec.ExecutionID]; dup {
					t.Errorf("execution %d recovered more than once!", rec.ExecutionID)
				}
				recoveredBy[rec.ExecutionID] = rec
			}
			mu.Unlock()
		}()
	}
	close(startCh)
	wg.Wait()

	if len(recoveredBy) != retryableCount+1 {
		t.Fatalf("expected %d uniquely recovered executions, got %d", retryableCount+1, len(recoveredBy))
	}

	// Verify final-attempt crash became dead_letter with attempts unchanged (2) and attempt 2 closed as lease_expired.
	finalDetail, err := execRepo.GetExecutionDetail(ctx, ingFinal.ExecutionID)
	if err != nil {
		t.Fatalf("detail final crash: %v", err)
	}
	if finalDetail.Status != domain.StatusDeadLetter || finalDetail.Attempts != 2 || len(finalDetail.AttemptHistory) != 2 {
		t.Fatalf("expected dead_letter attempts=2 after final-attempt crash, got %+v", finalDetail)
	}
	att2 := finalDetail.AttemptHistory[1]
	if att2.Status != domain.AttemptStatusLeaseExpired || att2.ErrorCode == nil || *att2.ErrorCode != domain.CodeLeaseExpired || att2.FinishedAt == nil {
		t.Fatalf("expected attempt 2 lease_expired, got %+v", att2)
	}

	// Verify all 12 others became retry_scheduled (stored pending, attempts=1 unchanged).
	var pendingRetried int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE status = 'pending' AND attempts = 1`).Scan(&pendingRetried); err != nil {
		t.Fatalf("count retried: %v", err)
	}
	if pendingRetried != retryableCount {
		t.Fatalf("expected %d pending(attempts=1) rows, got %d", retryableCount, pendingRetried)
	}
}

func TestM3ExecutionAPI_ListDetailAndReplayWithUseCurrentFlow(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	type hit struct {
		path string
		key  string
	}
	var (
		mu   sync.Mutex
		hits []hit
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, hit{path: r.URL.Path, key: r.Header.Get("Idempotency-Key")})
		mu.Unlock()
		switch r.URL.Path {
		case "/bad-v1":
			w.WriteHeader(http.StatusBadRequest)
		case "/good-v2":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	srvURL, _ := url.Parse(srv.URL)
	targetHost := "replay-api.local"
	origin := "http://" + targetHost + ":" + srvURL.Port()

	adminHeader := strings.Repeat("m", 32)
	webhookHeader := strings.Repeat("w", 32)

	flowRepo := mysqlrepo.NewFlowRepository(db)
	execRepo := mysqlrepo.NewExecutionRepository(db)
	flowUC := usecases.NewFlowUsecase(flowRepo, engine.CompileOptions{
		AllowedOrigins:    []string{origin},
		DevPrivateOrigin:  origin,
		MaxFlowYAMLBytes:  65536,
		MaxAttemptTimeout: 15 * time.Second,
		LookupEnv:         func(string) (string, bool, error) { return "", false, nil },
	})
	const maxActiveQuota = 2
	webhookUC := usecases.NewWebhookUsecase(execRepo, maxActiveQuota)
	execUC := usecases.NewExecutionUsecase(execRepo, maxActiveQuota)

	app := controllers.NewServer(controllers.ServerDeps{
		Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
		FlowUC:           flowUC,
		WebhookUC:        webhookUC,
		ExecutionUC:      execUC,
		AdminAPIKey:      adminHeader,
		WebhookTokens:    map[string]string{"replay-flow": webhookHeader},
		MaxBodyBytes:     1048576,
		MaxFlowYAMLBytes: 65536,
		MaxPayloadBytes:  1048576,
	})

	doAPI := func(method, target string, headers map[string]string, body []byte) (*http.Response, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req := httptest.NewRequest(method, target, rdr)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := app.Test(req, -1)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, b
	}

	flowYAMLv1 := fmt.Sprintf(`apiVersion: alurjet/v1
kind: Flow
metadata:
  name: Replay Flow v1
  slug: replay-flow
spec:
  trigger:
    type: webhook
  steps:
    - id: forward
      type: http
      method: POST
      url: "%s/bad-v1"
      timeout: 5s
  retry:
    maxAttempts: 2
    initialDelay: 2s
`, origin)

	flowYAMLv2 := strings.Replace(flowYAMLv1, "/bad-v1", "/good-v2", 1)

	adminAuth := map[string]string{"Authorization": "Bearer " + adminHeader}

	// 1. Create v1 flow via API.
	resp, body := doAPI(http.MethodPost, "/api/v1/flows", map[string]string{
		"Authorization": "Bearer " + adminHeader,
		"Content-Type":  "application/yaml",
	}, []byte(flowYAMLv1))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create flow v1: %d %s", resp.StatusCode, string(body))
	}

	// 2. Ingest webhook via API -> 202.
	resp, body = doAPI(http.MethodPost, "/api/v1/webhooks/replay-flow", map[string]string{
		"X-Webhook-Token": webhookHeader,
		"X-Event-ID":      "evt-replay-src",
		"Content-Type":    "application/json",
	}, []byte(`{"order_id":"ORD-RP","total":77}`))
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("ingest webhook: %d %s", resp.StatusCode, string(body))
	}
	var ingEnv struct {
		Data struct {
			ExecutionID string `json:"execution_id"`
			Status      string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &ingEnv); err != nil {
		t.Fatalf("unmarshal ingest: %v", err)
	}
	sourceID := ingEnv.Data.ExecutionID

	// 3. Replay while still pending -> 409 REPLAY_NOT_ALLOWED.
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-too-early",
	}, nil)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), domain.CodeReplayNotAllowed) {
		t.Fatalf("expected 409 REPLAY_NOT_ALLOWED on pending execution, got %d %s", resp.StatusCode, string(body))
	}

	// 4. Process source execution -> hits /bad-v1 (400) -> dead_letter.
	runner := makeTestWorker(db, origin, targetHost, srvURL.Host, nil)
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("process source: worked=%v err=%v", worked, err)
	}

	// 5. Verify GET /api/v1/executions filters & GET /api/v1/executions/{id}.
	resp, body = doAPI(http.MethodGet, "/api/v1/executions?flow=replay-flow&status=dead_letter&event_id=evt-replay-src", adminAuth, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), sourceID) || !strings.Contains(string(body), `"total":1`) {
		t.Fatalf("unexpected list response: %d %s", resp.StatusCode, string(body))
	}
	resp, body = doAPI(http.MethodGet, "/api/v1/executions?flow=non-existent-slug", adminAuth, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"data":[]`) || !strings.Contains(string(body), `"total":0`) {
		t.Fatalf("unknown flow must return 200 empty list: %d %s", resp.StatusCode, string(body))
	}
	resp, body = doAPI(http.MethodGet, "/api/v1/executions/"+sourceID, adminAuth, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"http_status":400`) || strings.Contains(string(body), `"ORD-RP"`) {
		t.Fatalf("unexpected detail response (or payload leaked): %d %s", resp.StatusCode, string(body))
	}

	// 6. Update flow to v2 (/good-v2) via PUT /api/v1/flows/replay-flow.
	resp, body = doAPI(http.MethodPut, "/api/v1/flows/replay-flow", map[string]string{
		"Authorization": "Bearer " + adminHeader,
		"Content-Type":  "application/yaml",
	}, []byte(flowYAMLv2))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update flow v2: %d %s", resp.StatusCode, string(body))
	}

	// 7. Replay #1 with default (use_current_flow=false) -> uses OLD snapshot (/bad-v1) & same outbound key!
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-old-snap",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("replay #1: %d %s", resp.StatusCode, string(body))
	}
	var replay1Env struct {
		Data struct {
			ExecutionID    string `json:"execution_id"`
			ReplayedFromID string `json:"replayed_from_id"`
			Status         string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &replay1Env); err != nil {
		t.Fatalf("unmarshal replay1: %v", err)
	}
	replay1ID := replay1Env.Data.ExecutionID
	if replay1Env.Data.ReplayedFromID != sourceID || replay1Env.Data.Status != domain.StatusPending {
		t.Fatalf("unexpected replay1 dto: %+v", replay1Env.Data)
	}

	// Must be immediately claimable on the first poll after commit!
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("replay1 must be immediately claimable: worked=%v err=%v", worked, err)
	}
	mu.Lock()
	if len(hits) != 2 || hits[1].path != "/bad-v1" || hits[1].key != sourceID {
		t.Fatalf("replay #1 should hit /bad-v1 with original key %s, got %+v", sourceID, hits)
	}
	mu.Unlock()

	// Verify GET detail exposes parent UUID (replayed_from_id == sourceID), not internal BIGINT.
	resp, body = doAPI(http.MethodGet, "/api/v1/executions/"+replay1ID, adminAuth, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"replayed_from_id":"`+sourceID+`"`) {
		t.Fatalf("replay1 detail missing parent public_id: %d %s", resp.StatusCode, string(body))
	}

	// 8. Replay #2 with SAME Idempotency-Key and use_current_flow=true -> returns replay #1 without creating a new row (ADR-008).
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=true", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-old-snap",
	}, nil)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(string(body), `"execution_id":"`+replay1ID+`"`) || !strings.Contains(string(body), `"status":"dead_letter"`) {
		t.Fatalf("duplicate replay key with different flag must return first replay: %d %s", resp.StatusCode, string(body))
	}

	// 9. Replay #3 with NEW Idempotency-Key and use_current_flow=true -> uses UPDATED v2 snapshot (/good-v2) -> succeeds!
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=true", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-current-flow",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("replay #3: %d %s", resp.StatusCode, string(body))
	}
	var replay3Env struct {
		Data struct {
			ExecutionID string `json:"execution_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &replay3Env); err != nil {
		t.Fatalf("unmarshal replay3: %v", err)
	}
	if worked, err := runner.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("replay3 must be immediately claimable: worked=%v err=%v", worked, err)
	}
	mu.Lock()
	if len(hits) != 3 || hits[2].path != "/good-v2" || hits[2].key != sourceID {
		t.Fatalf("replay #3 should hit /good-v2 with original key %s, got %+v", sourceID, hits)
	}
	mu.Unlock()
	detail3, err := execRepo.GetExecutionDetail(ctx, replay3Env.Data.ExecutionID)
	if err != nil || detail3.Status != domain.StatusSucceeded {
		t.Fatalf("expected replay3 succeeded, got %+v err=%v", detail3, err)
	}

	// 10. Concurrent replay deduplication (8 goroutines, same Idempotency-Key -> 1 row, all 202 with same ID).
	const conc = 8
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	concIDs := make([]string, conc)
	concErrs := make([]error, conc)
	wg.Add(conc)
	for i := 0; i < conc; i++ {
		idx := i
		go func() {
			defer wg.Done()
			<-startCh
			res, err := execUC.ReplayExecution(ctx, sourceID, "rk-concurrent", true)
			if err != nil {
				concErrs[idx] = err
				return
			}
			concIDs[idx] = res.ExecutionID
		}()
	}
	close(startCh)
	wg.Wait()

	for i := 0; i < conc; i++ {
		if concErrs[i] != nil {
			t.Fatalf("concurrent replay %d failed: %v", i, concErrs[i])
		}
		if concIDs[i] != concIDs[0] {
			t.Fatalf("concurrent replay %d returned different id %s vs %s", i, concIDs[i], concIDs[0])
		}
	}

	// 11. Soft quota on replay: active=1 (from rk-concurrent), add 1 more pending -> active=2 (full = maxActiveQuota).
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=true", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-fill-slot-2",
	}, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("fill slot 2: %d %s", resp.StatusCode, string(body))
	}

	// New key when full -> 429 FLOW_CAPACITY_EXCEEDED with Retry-After: 5.
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=true", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-over-quota",
	}, nil)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "5" || !strings.Contains(string(body), domain.CodeFlowCapacityExceeded) {
		t.Fatalf("expected 429 + Retry-After: 5 when quota full, got %d Retry-After=%q %s", resp.StatusCode, resp.Header.Get("Retry-After"), string(body))
	}

	// Existing committed replay key STILL returns 202 when quota is full!
	resp, body = doAPI(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=true", map[string]string{
		"Authorization":   "Bearer " + adminHeader,
		"Idempotency-Key": "rk-concurrent",
	}, nil)
	if resp.StatusCode != http.StatusAccepted || !strings.Contains(string(body), concIDs[0]) {
		t.Fatalf("committed replay dedup must still return 202 when full: %d %s", resp.StatusCode, string(body))
	}
}

func TestM3RetentionAndConcurrentIngestWorkerMetrics(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	srvURL, _ := url.Parse(srv.URL)
	targetHost := "retention-target.local"
	origin := "http://" + targetHost + ":" + srvURL.Port()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := compileCustomFlowYAML(t, "retention-flow", origin+"/ok", origin, "5s", 3)
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("create flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)
	execUC := usecases.NewExecutionUsecase(execRepo, 250)
	payload := []byte(`{"order_id":"RET","total":5}`)

	// Seed 6 executions:
	// - oldSucceeded (>14d): deleted + attempt cascaded
	// - oldDeadParent (>14d, parent of freshReplayChild): deleted + attempt cascaded, child replayed_from_id -> NULL
	// - oldPending (>14d): MUST NOT be deleted
	// - oldRunning (>14d): MUST NOT be deleted
	// - freshSucceeded (<14d): MUST NOT be deleted
	// - freshReplayChild (<14d): MUST NOT be deleted, replayed_from_id becomes NULL
	ingest := func(ev string) string {
		t.Helper()
		res, err := webhookUC.IngestWebhook(ctx, flow.Slug, ev, payload)
		if err != nil {
			t.Fatalf("ingest %s: %v", ev, err)
		}
		return res.ExecutionID
	}

	oldSuccID := ingest("evt-old-succ")
	oldDeadID := ingest("evt-old-dead")
	oldPendID := ingest("evt-old-pend")
	oldRunID := ingest("evt-old-run")
	freshSuccID := ingest("evt-fresh-succ")

	// Mark statuses and seed attempt rows for old terminal records.
	setState := func(pubID, st string, daysAgo int, addAttempt bool) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
			UPDATE executions
			SET status = ?,
			    attempts = IF(? = 'pending', 0, 1),
			    available_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY),
			    created_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY),
			    updated_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY)
			WHERE public_id = ?`,
			st, st, daysAgo, daysAgo, daysAgo, pubID,
		); err != nil {
			t.Fatalf("setState %s: %v", pubID, err)
		}
		if addAttempt {
			tok, _ := domain.NewUUIDv4()
			if _, err := db.ExecContext(ctx, `
				INSERT INTO execution_attempts (execution_id, attempt_no, lease_token, status, started_at, finished_at)
				SELECT id, 1, ?, 'succeeded', DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY), DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY)
				FROM executions WHERE public_id = ?`,
				tok, daysAgo, daysAgo, pubID,
			); err != nil {
				t.Fatalf("seed attempt %s: %v", pubID, err)
			}
		}
	}

	setState(oldSuccID, domain.StatusSucceeded, 15, true)
	setState(oldDeadID, domain.StatusDeadLetter, 20, true)
	setState(oldPendID, domain.StatusPending, 30, false)
	setState(oldRunID, domain.StatusRunning, 30, true)
	setState(freshSuccID, domain.StatusSucceeded, 2, true)

	// Create a fresh replay child pointing to oldDeadID before retention runs.
	replayChild, err := execUC.ReplayExecution(ctx, oldDeadID, "rk-retention-child", false)
	if err != nil {
		t.Fatalf("create replay child: %v", err)
	}

	// Verify GetQueueStats measures positive oldest_ready_age_seconds (oldPendID is 30 days old).
	stats, err := execRepo.GetQueueStats(ctx)
	if err != nil {
		t.Fatalf("GetQueueStats: %v", err)
	}
	if stats.OldestReadyAgeSeconds < 3600 {
		t.Fatalf("expected OldestReadyAgeSeconds > 3600 for 30-day-old pending row, got %f", stats.OldestReadyAgeSeconds)
	}

	// Run retention (RetentionDays=14, RetentionBatch=2).
	runner := makeTestWorker(db, origin, targetHost, srvURL.Host, nil)
	deleted, err := runner.RunRetentionOnce(ctx)
	if err != nil {
		t.Fatalf("RunRetentionOnce: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("expected exactly 2 expired terminal rows deleted, got %d", deleted)
	}

	// Deleted rows must return ErrExecutionNotFound.
	for _, gone := range []string{oldSuccID, oldDeadID} {
		if _, err := execRepo.GetExecutionDetail(ctx, gone); !errors.Is(err, domain.ErrExecutionNotFound) {
			t.Fatalf("expected %s deleted by retention, got err=%v", gone, err)
		}
	}
	// Preserved rows must still exist.
	for _, kept := range []string{oldPendID, oldRunID, freshSuccID} {
		if _, err := execRepo.GetExecutionDetail(ctx, kept); err != nil {
			t.Fatalf("expected %s preserved by retention, got err=%v", kept, err)
		}
	}
	// Child replay preserved with replayed_from_id == nil (ON DELETE SET NULL).
	childDetail, err := execRepo.GetExecutionDetail(ctx, replayChild.ExecutionID)
	if err != nil {
		t.Fatalf("child detail after parent retention: %v", err)
	}
	if childDetail.ReplayedFromID != nil {
		t.Fatalf("expected child replayed_from_id=nil after parent deleted, got %q", *childDetail.ReplayedFromID)
	}
	// Only 2 attempts should remain (oldRunID + freshSuccID); attempts of oldSuccID & oldDeadID cascaded.
	var remainingAttempts int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM execution_attempts`).Scan(&remainingAttempts); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if remainingAttempts != 2 {
		t.Fatalf("expected 2 remaining attempts after cascade delete, got %d", remainingAttempts)
	}

	// Concurrent ingest + worker processing test (verifying no deadlock/lock-wait failure).
	const concurrentEvents = 15
	workerCtx, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan error, 1)
	go func() {
		workerDone <- runner.Run(workerCtx)
	}()

	var ingestWG sync.WaitGroup
	ingestWG.Add(concurrentEvents)
	for i := 0; i < concurrentEvents; i++ {
		idx := i
		go func() {
			defer ingestWG.Done()
			if _, err := webhookUC.IngestWebhook(ctx, flow.Slug, fmt.Sprintf("evt-conc-run-%02d", idx), payload); err != nil {
				t.Errorf("concurrent ingest %d failed: %v", idx, err)
			}
		}()
	}
	ingestWG.Wait()

	// Wait until all pending executions (oldPendID + replayChild + 15 concurrent events = 17) are drained by worker.
	waitDeadline := time.Now().Add(10 * time.Second)
	for {
		var pendingCnt int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM executions WHERE status = 'pending'`).Scan(&pendingCnt); err != nil {
			cancelWorker()
			t.Fatalf("count pending: %v", err)
		}
		if pendingCnt == 0 {
			break
		}
		if time.Now().After(waitDeadline) {
			cancelWorker()
			t.Fatalf("timed out waiting for concurrent worker to drain %d pending executions", pendingCnt)
		}
		time.Sleep(50 * time.Millisecond)
	}

	cancelWorker()
	if err := <-workerDone; err != nil {
		t.Fatalf("worker shutdown error: %v", err)
	}
}
