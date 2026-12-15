//go:build integration

package integration

import (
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
	"testing"
	"time"

	httpconnector "github.com/lathief/AlurJet/internal/connectors/http"
	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
	"github.com/lathief/AlurJet/internal/metrics"
	mysqlrepo "github.com/lathief/AlurJet/internal/repositories/mysql"
	"github.com/lathief/AlurJet/internal/usecases"
	"github.com/lathief/AlurJet/internal/worker"
)

type staticResolver struct {
	ips map[string][]net.IPAddr
}

func (r staticResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	return r.ips[host], nil
}

func compileTestFlowYAML(t *testing.T, slug, targetURL, origin string, withAuth bool) *domain.Flow {
	t.Helper()
	headerBlock := ""
	if withAuth {
		headerBlock = "      headers:\n        Authorization: \"Bearer ${ALURJET_FLOW_TARGET_TOKEN}\"\n"
	}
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
        rate: "$.rate"
    - id: forward
      type: http
      method: POST
      url: "%s"
%s      timeout: 5s
  retry:
    maxAttempts: 3
    initialDelay: 2s
`, slug, slug, targetURL, headerBlock)

	compiled, compiledJSON, err := engine.Compile([]byte(rawYAML), engine.CompileOptions{
		AllowedOrigins:    []string{origin},
		DevPrivateOrigin:  origin,
		MaxFlowYAMLBytes:  65536,
		MaxAttemptTimeout: 15 * time.Second,
		LookupEnv: func(name string) (string, bool, error) {
			if name == "ALURJET_FLOW_TARGET_TOKEN" {
				return "integration-secret-token-never-persisted", true, nil
			}
			return "", false, nil
		},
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

func TestWorkerClaim_ExplainUsesIndexWithoutFilesort(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := compileTestFlowYAML(t, "explain-flow", "http://mock-api:8081/orders", "http://mock-api:8081", false)
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("create flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	uc := usecases.NewWebhookUsecase(execRepo, 250)
	for i := 0; i < 25; i++ {
		if _, err := uc.IngestWebhook(ctx, flow.Slug, fmt.Sprintf("evt-%02d", i), []byte(`{"order_id":"O","total":1,"rate":0.5}`)); err != nil {
			t.Fatalf("ingest %d: %v", i, err)
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE TABLE executions`); err != nil {
		t.Fatalf("ANALYZE TABLE executions: %v", err)
	}

	rows, err := db.QueryContext(ctx, `
		EXPLAIN SELECT id FROM executions
		WHERE status = 'pending' AND available_at <= UTC_TIMESTAMP(3)
		ORDER BY available_at, id
		LIMIT 1
		FOR UPDATE SKIP LOCKED`)
	if err != nil {
		t.Fatalf("EXPLAIN claim query: %v", err)
	}
	defer func() { _ = rows.Close() }()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("EXPLAIN columns: %v", err)
	}
	var keyUsed, extra string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan EXPLAIN: %v", err)
		}
		for i, c := range cols {
			if c == "key" {
				keyUsed = vals[i].String
			}
			if c == "Extra" {
				extra = vals[i].String
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN rows err: %v", err)
	}

	if keyUsed != "ix_exec_ready" {
		t.Fatalf("expected EXPLAIN key=ix_exec_ready, got %q (Extra=%q)", keyUsed, extra)
	}
	if strings.Contains(strings.ToLower(extra), "filesort") {
		t.Fatalf("expected EXPLAIN without filesort, got Extra=%q", extra)
	}
}

func TestWorkerClaim_ConcurrentSingleClaimAndFencingErrLostLease(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := compileTestFlowYAML(t, "claim-flow", "http://mock-api:8081/orders", "http://mock-api:8081", false)
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("create flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	uc := usecases.NewWebhookUsecase(execRepo, 250)

	const totalJobs = 10
	for i := 0; i < totalJobs; i++ {
		if _, err := uc.IngestWebhook(ctx, flow.Slug, fmt.Sprintf("job-%02d", i), []byte(`{"order_id":"O","total":1,"rate":0.5}`)); err != nil {
			t.Fatalf("ingest job %d: %v", i, err)
		}
	}

	// Four concurrent workers compete to claim all 10 pending jobs.
	var (
		mu      sync.Mutex
		claimed = make(map[uint64]*domain.ClaimedExecution)
		wg      sync.WaitGroup
	)
	const workers = 4
	startCh := make(chan struct{})
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			<-startCh
			for {
				tok, err := domain.NewUUIDv4()
				if err != nil {
					t.Errorf("uuid: %v", err)
					return
				}
				c, err := execRepo.ClaimNext(ctx, tok, 60*time.Second)
				if err != nil {
					t.Errorf("ClaimNext: %v", err)
					return
				}
				if c == nil {
					return
				}
				mu.Lock()
				if _, dup := claimed[c.ID]; dup {
					t.Errorf("execution %d claimed twice!", c.ID)
				}
				claimed[c.ID] = c
				mu.Unlock()
			}
		}()
	}
	close(startCh)
	wg.Wait()

	if len(claimed) != totalJobs {
		t.Fatalf("expected %d uniquely claimed executions, got %d", totalJobs, len(claimed))
	}

	var attemptRows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM execution_attempts`).Scan(&attemptRows); err != nil {
		t.Fatalf("count attempts: %v", err)
	}
	if attemptRows != totalJobs {
		t.Fatalf("expected %d attempt rows, got %d", totalJobs, attemptRows)
	}

	// Pick one claimed execution, expire its lease using MySQL clock, and verify Finalize returns ErrLostLease.
	var victim *domain.ClaimedExecution
	for _, c := range claimed {
		victim = c
		break
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE executions SET lease_until = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 SECOND) WHERE id = ?`,
		victim.ID,
	); err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	status200 := uint16(200)
	err := execRepo.Finalize(ctx, domain.FinalizeExecutionParams{
		ExecutionID:   victim.ID,
		AttemptNo:     victim.AttemptNo,
		LeaseToken:    victim.LeaseToken,
		NextStatus:    domain.StatusSucceeded,
		AttemptStatus: domain.AttemptStatusSucceeded,
		HTTPStatus:    &status200,
	})
	if !errors.Is(err, domain.ErrLostLease) {
		t.Fatalf("expected ErrLostLease for expired lease, got %v", err)
	}

	// Verify execution and attempt remain unchanged ('running').
	var execStatus, attStatus string
	if err := db.QueryRowContext(ctx, `SELECT status FROM executions WHERE id = ?`, victim.ID).Scan(&execStatus); err != nil {
		t.Fatalf("query victim status: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status FROM execution_attempts WHERE execution_id = ? AND attempt_no = ?`, victim.ID, victim.AttemptNo).Scan(&attStatus); err != nil {
		t.Fatalf("query victim attempt status: %v", err)
	}
	if execStatus != domain.StatusRunning || attStatus != domain.AttemptStatusRunning {
		t.Fatalf("expected unchanged running/running after ErrLostLease, got exec=%s attempt=%s", execStatus, attStatus)
	}
}

func TestWorkerEndToEnd_SuccessFailOnce400AndOutboundLimit(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	type hit struct {
		path string
		key  string
		auth string
		body string
	}
	var (
		mu       sync.Mutex
		hits     []hit
		failOnce = make(map[string]int)
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		key := r.Header.Get("Idempotency-Key")
		auth := r.Header.Get("Authorization")
		mu.Lock()
		hits = append(hits, hit{path: r.URL.Path, key: key, auth: auth, body: string(b)})
		seen := failOnce[key]
		if r.URL.Path == "/fail-once" {
			failOnce[key] = seen + 1
		}
		mu.Unlock()

		switch r.URL.Path {
		case "/orders":
			w.WriteHeader(http.StatusOK)
		case "/fail-once":
			if seen == 0 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/bad-request":
			w.WriteHeader(http.StatusBadRequest)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	srvURL, _ := url.Parse(srv.URL)
	targetHost := "mock-api.local"
	origin := "http://" + targetHost + ":" + srvURL.Port()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flowOK := compileTestFlowYAML(t, "orders-ok", origin+"/orders", origin, true)
	flowFailOnce := compileTestFlowYAML(t, "orders-fail-once", origin+"/fail-once", origin, false)
	flowBadReq := compileTestFlowYAML(t, "orders-400", origin+"/bad-request", origin, false)

	for _, f := range []*domain.Flow{flowOK, flowFailOnce, flowBadReq} {
		if err := flowRepo.Create(ctx, f); err != nil {
			t.Fatalf("create flow %s: %v", f.Slug, err)
		}
	}

	const secretVal = "integration-secret-token-never-persisted"
	newRunnerWithMaxOutbound := func(maxOut int64) *worker.Runner {
		execRepo := mysqlrepo.NewExecutionRepository(db)
		conn := httpconnector.New(httpconnector.Options{
			AllowedOrigins:         []string{origin},
			DevPrivateOrigin:       origin,
			MaxOutboundBytes:       maxOut,
			MaxResponseHeaderBytes: 65536,
			LookupEnv: func(name string) (string, bool, error) {
				if name == "ALURJET_FLOW_TARGET_TOKEN" {
					return secretVal, true, nil
				}
				return "", false, nil
			},
			Resolver: staticResolver{
				ips: map[string][]net.IPAddr{targetHost: {{IP: net.ParseIP("172.20.0.10")}}},
			},
			BaseDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, srvURL.Host)
			},
		})
		proc := usecases.NewExecutionProcessor(execRepo, conn, 15*time.Second, func() float64 { return 0 })
		logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
		return worker.NewRunner(worker.Options{
			Logger:        logger,
			Repo:          execRepo,
			Processor:     proc,
			Metrics:       metrics.New(),
			LeaseDuration: 60 * time.Second,
			JitterFn:      func() float64 { return 0 },
		})
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)
	r := newRunnerWithMaxOutbound(1048576)

	// Case A: success + JSON number precision + Authorization header resolved at dispatch (not stored in DB).
	precisionPayload := []byte(`{"order_id":"ORD-PREC","total":9007199254740993,"rate":0.123456789012345678901}`)
	ingOK, err := webhookUC.IngestWebhook(ctx, "orders-ok", "evt-prec", precisionPayload)
	if err != nil {
		t.Fatalf("ingest ok: %v", err)
	}
	var snapInDB string
	if err := db.QueryRowContext(ctx, `SELECT flow_snapshot FROM executions WHERE public_id = ?`, ingOK.ExecutionID).Scan(&snapInDB); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if strings.Contains(snapInDB, secretVal) {
		t.Fatalf("secret header value leaked into flow_snapshot!")
	}
	if worked, err := r.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("claim ok failed: worked=%v err=%v", worked, err)
	}
	mu.Lock()
	if len(hits) != 1 {
		t.Fatalf("expected 1 target hit, got %d", len(hits))
	}
	firstHit := hits[0]
	mu.Unlock()
	wantJSON := `{"amount":9007199254740993,"orderNumber":"ORD-PREC","rate":0.123456789012345678901}`
	if firstHit.body != wantJSON {
		t.Fatalf("JSON number precision mismatch: got %s, want %s", firstHit.body, wantJSON)
	}
	if firstHit.key != ingOK.ExecutionID || firstHit.auth != "Bearer "+secretVal {
		t.Fatalf("unexpected headers: key=%q auth=%q", firstHit.key, firstHit.auth)
	}

	// Case B: fail_once (500 -> pending with future available_at & attempts=1 -> retry succeeds with same key).
	ingFail, err := webhookUC.IngestWebhook(ctx, "orders-fail-once", "evt-fail-once", precisionPayload)
	if err != nil {
		t.Fatalf("ingest fail_once: %v", err)
	}
	if worked, err := r.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("attempt 1 fail_once: worked=%v err=%v", worked, err)
	}

	var st string
	var att uint16
	var isFuture int
	if err := db.QueryRowContext(ctx, `
		SELECT status, attempts, (available_at > UTC_TIMESTAMP(3))
		FROM executions WHERE public_id = ?`,
		ingFail.ExecutionID,
	).Scan(&st, &att, &isFuture); err != nil {
		t.Fatalf("query fail_once state: %v", err)
	}
	if st != domain.StatusPending || att != 1 || isFuture != 1 {
		t.Fatalf("expected pending/attempts=1/future available_at, got status=%s att=%d future=%d", st, att, isFuture)
	}

	// Verify GetQueueStats reports derived retry_scheduled == 1.
	stats, err := execRepo.GetQueueStats(ctx)
	if err != nil {
		t.Fatalf("GetQueueStats: %v", err)
	}
	if stats.RetryScheduled != 1 || stats.Succeeded != 1 {
		t.Fatalf("expected RetryScheduled=1 Succeeded=1, got %+v", stats)
	}

	// Fast-forward available_at in MySQL and run attempt 2 -> must succeed with same Idempotency-Key.
	if _, err := db.ExecContext(ctx, `UPDATE executions SET available_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 SECOND) WHERE public_id = ?`, ingFail.ExecutionID); err != nil {
		t.Fatalf("make retry due: %v", err)
	}
	if worked, err := r.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("attempt 2 fail_once: worked=%v err=%v", worked, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status, attempts FROM executions WHERE public_id = ?`, ingFail.ExecutionID).Scan(&st, &att); err != nil {
		t.Fatalf("query fail_once final: %v", err)
	}
	if st != domain.StatusSucceeded || att != 2 {
		t.Fatalf("expected succeeded after 2 attempts, got status=%s attempts=%d", st, att)
	}
	mu.Lock()
	failOnceKeys := []string{hits[1].key, hits[2].key}
	mu.Unlock()
	if failOnceKeys[0] != ingFail.ExecutionID || failOnceKeys[1] != ingFail.ExecutionID {
		t.Fatalf("retry must reuse outbound Idempotency-Key %q, got %v", ingFail.ExecutionID, failOnceKeys)
	}

	// Case C: 400 permanent -> dead_letter without retry.
	ing400, err := webhookUC.IngestWebhook(ctx, "orders-400", "evt-400", precisionPayload)
	if err != nil {
		t.Fatalf("ingest 400: %v", err)
	}
	if worked, err := r.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("claim 400: worked=%v err=%v", worked, err)
	}
	var errCode sql.NullString
	var httpSt sql.NullInt32
	if err := db.QueryRowContext(ctx, `
		SELECT e.status, e.attempts, a.error_code, a.http_status
		FROM executions e
		JOIN execution_attempts a ON a.execution_id = e.id
		WHERE e.public_id = ?`,
		ing400.ExecutionID,
	).Scan(&st, &att, &errCode, &httpSt); err != nil {
		t.Fatalf("query 400 result: %v", err)
	}
	if st != domain.StatusDeadLetter || att != 1 || errCode.String != domain.CodeTargetStatusRejected || !httpSt.Valid || httpSt.Int32 != 400 {
		t.Fatalf("expected dead_letter 400 TARGET_STATUS_REJECTED, got st=%s att=%d code=%v http=%v", st, att, errCode, httpSt)
	}

	// Case D: outbound payload exceeding limit -> dead_letter with OUTBOUND_PAYLOAD_TOO_LARGE and ZERO target hits.
	hitsBefore := len(hits)
	rSmall := newRunnerWithMaxOutbound(16)
	ingBig, err := webhookUC.IngestWebhook(ctx, "orders-ok", "evt-too-big", precisionPayload)
	if err != nil {
		t.Fatalf("ingest big: %v", err)
	}
	if worked, err := rSmall.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("claim big: worked=%v err=%v", worked, err)
	}
	if err := db.QueryRowContext(ctx, `
		SELECT e.status, a.error_code, a.http_status
		FROM executions e
		JOIN execution_attempts a ON a.execution_id = e.id
		WHERE e.public_id = ?`,
		ingBig.ExecutionID,
	).Scan(&st, &errCode, &httpSt); err != nil {
		t.Fatalf("query big result: %v", err)
	}
	if st != domain.StatusDeadLetter || errCode.String != domain.CodeOutboundPayloadTooLarge || httpSt.Valid {
		t.Fatalf("expected dead_letter OUTBOUND_PAYLOAD_TOO_LARGE with NULL http_status, got st=%s code=%v http=%v", st, errCode, httpSt)
	}
	mu.Lock()
	hitsAfter := len(hits)
	mu.Unlock()
	if hitsAfter != hitsBefore {
		t.Fatalf("oversized outbound payload must not contact target: before=%d after=%d", hitsBefore, hitsAfter)
	}
}

func TestWorkerRecovery_CrashAfterPostReschedulesWithSameKey(t *testing.T) {
	db := openTestDB(t)
	resetAndMigrate(t, db)
	ctx := context.Background()

	type postRecord struct {
		key  string
		body string
	}
	var (
		mu    sync.Mutex
		posts []postRecord
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		posts = append(posts, postRecord{key: r.Header.Get("Idempotency-Key"), body: string(b)})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	srvURL, _ := url.Parse(srv.URL)
	targetHost := "mock-crash.local"
	origin := "http://" + targetHost + ":" + srvURL.Port()

	flowRepo := mysqlrepo.NewFlowRepository(db)
	flow := compileTestFlowYAML(t, "crash-flow", origin+"/orders", origin, false)
	if err := flowRepo.Create(ctx, flow); err != nil {
		t.Fatalf("create flow: %v", err)
	}

	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, 250)
	ing, err := webhookUC.IngestWebhook(ctx, flow.Slug, "evt-crash-1", []byte(`{"order_id":"ORD-CRASH","total":42,"rate":1.25}`))
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}

	conn := httpconnector.New(httpconnector.Options{
		AllowedOrigins:   []string{origin},
		DevPrivateOrigin: origin,
		Resolver:         staticResolver{ips: map[string][]net.IPAddr{targetHost: {{IP: net.ParseIP("172.20.0.11")}}}},
		BaseDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, srvURL.Host)
		},
	})

	// 1. Worker A claims execution, transforms and sends POST to target, then CRASHES before Finalize!
	tok1, _ := domain.NewUUIDv4()
	claimed1, err := execRepo.ClaimNext(ctx, tok1, 60*time.Second)
	if err != nil || claimed1 == nil {
		t.Fatalf("claim 1 failed: c=%v err=%v", claimed1, err)
	}
	var compiled engine.CompiledFlow
	if err := json.Unmarshal([]byte(claimed1.FlowSnapshot), &compiled); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	body1, err := engine.ExecuteValidateAndTransform(&compiled, []byte(claimed1.PayloadJSON))
	if err != nil {
		t.Fatalf("transform: %v", err)
	}
	res1 := conn.Dispatch(ctx, httpconnector.DispatchRequest{
		HTTP:           compiled.HTTP,
		Body:           body1,
		IdempotencyKey: claimed1.OutboundIdempotencyKey,
	})
	if res1.Outcome != httpconnector.OutcomeSucceeded {
		t.Fatalf("expected mock target to receive POST before crash, got %+v", res1)
	}
	// Simulated crash: Finalize is NOT called!

	// 2. Advance lease_until into the past using MySQL time, then run startup recovery on Worker B.
	if _, err := db.ExecContext(ctx, `UPDATE executions SET lease_until = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 SECOND) WHERE id = ?`, claimed1.ID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	proc := usecases.NewExecutionProcessor(execRepo, conn, 15*time.Second, func() float64 { return 0 })
	runnerB := worker.NewRunner(worker.Options{
		Logger:        slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Repo:          execRepo,
		Processor:     proc,
		Metrics:       metrics.New(),
		LeaseDuration: 60 * time.Second,
		RecoveryBatch: 50,
		JitterFn:      func() float64 { return 0 },
	})

	recovered, err := runnerB.RunRecoveryOnce(ctx)
	if err != nil {
		t.Fatalf("RunRecoveryOnce: %v", err)
	}
	if len(recovered) != 1 || recovered[0].PublicID != ing.ExecutionID || recovered[0].NextStatus != domain.StatusPending {
		t.Fatalf("unexpected recovery result: %+v", recovered)
	}

	// Second recovery pass must be a no-op (attempt closed exactly once).
	recovered2, err := runnerB.RunRecoveryOnce(ctx)
	if err != nil || len(recovered2) != 0 {
		t.Fatalf("expected second recovery pass to be no-op, got %+v err=%v", recovered2, err)
	}

	// Verify attempts was NOT incremented by recovery and attempt 1 is lease_expired.
	var execStatus string
	var attempts uint16
	var att1Status, att1Err string
	if err := db.QueryRowContext(ctx, `SELECT status, attempts FROM executions WHERE id = ?`, claimed1.ID).Scan(&execStatus, &attempts); err != nil {
		t.Fatalf("query recovered execution: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status, error_code FROM execution_attempts WHERE execution_id = ? AND attempt_no = 1`, claimed1.ID).Scan(&att1Status, &att1Err); err != nil {
		t.Fatalf("query attempt 1: %v", err)
	}
	if execStatus != domain.StatusPending || attempts != 1 || att1Status != domain.AttemptStatusLeaseExpired || att1Err != domain.CodeLeaseExpired {
		t.Fatalf("unexpected post-recovery state: exec=%s att=%d att1=%s/%s", execStatus, attempts, att1Status, att1Err)
	}

	// 3. Make execution due and let Worker B claim & complete attempt 2.
	if _, err := db.ExecContext(ctx, `UPDATE executions SET available_at = DATE_SUB(UTC_TIMESTAMP(3), INTERVAL 1 SECOND) WHERE id = ?`, claimed1.ID); err != nil {
		t.Fatalf("make recovered job due: %v", err)
	}
	if worked, err := runnerB.ClaimAndProcessOne(ctx); err != nil || !worked {
		t.Fatalf("worker B claim 2: worked=%v err=%v", worked, err)
	}

	if err := db.QueryRowContext(ctx, `SELECT status, attempts FROM executions WHERE id = ?`, claimed1.ID).Scan(&execStatus, &attempts); err != nil {
		t.Fatalf("query final execution: %v", err)
	}
	if execStatus != domain.StatusSucceeded || attempts != 2 {
		t.Fatalf("expected succeeded/attempts=2 after recovery retry, got %s/%d", execStatus, attempts)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(posts) != 2 {
		t.Fatalf("expected 2 POSTs to mock target (before crash + after recovery), got %d", len(posts))
	}
	if posts[0].key != ing.ExecutionID || posts[1].key != ing.ExecutionID {
		t.Fatalf("expected identical Idempotency-Key %q across crash recovery, got %+v", ing.ExecutionID, posts)
	}
	if posts[0].body != posts[1].body {
		t.Fatalf("expected identical transformed body across crash recovery, got %+v", posts)
	}
}
