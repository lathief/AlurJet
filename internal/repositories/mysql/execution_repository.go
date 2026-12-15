package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/lathief/AlurJet/internal/domain"
)

// ExecutionRepository persists executions and attempts in MySQL.
type ExecutionRepository struct {
	db *sql.DB
}

// NewExecutionRepository constructs an ExecutionRepository backed by sql.DB.
func NewExecutionRepository(db *sql.DB) *ExecutionRepository {
	return &ExecutionRepository{db: db}
}

// IngestWebhook deduplicates by (flow_id, event_id), checks soft per-flow quota without locking
// the flow row (ADR-007), and inserts a pending execution with MySQL UTC_TIMESTAMP(3) available_at.
func (r *ExecutionRepository) IngestWebhook(ctx context.Context, params domain.IngestWebhookParams) (*domain.IngestWebhookResult, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin ingest tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Read committed flow without FOR UPDATE lock (ADR-007).
	var flowID uint64
	var compiledSnapshot string
	err = tx.QueryRowContext(ctx,
		`SELECT id, compiled_definition_json FROM flows WHERE slug = ?`,
		params.FlowSlug,
	).Scan(&flowID, &compiledSnapshot)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrFlowNotFound
		}
		return nil, fmt.Errorf("lookup flow for ingest: %w", err)
	}

	// Step 7: deduplication precedes soft quota check so retries of committed events still return 202.
	existing, found, err := lookupExecutionByEvent(ctx, tx, flowID, params.EventID, params.PayloadHash)
	if err != nil {
		return nil, err
	}
	if found {
		return existing, nil
	}

	// Step 8: soft active capacity probe per flow using ix_exec_flow_status.
	var activeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (
			SELECT 1 FROM executions
			WHERE flow_id = ? AND status IN ('pending', 'running')
			LIMIT ?
		) AS t`,
		flowID, params.MaxActivePerFlow,
	).Scan(&activeCount); err != nil {
		return nil, fmt.Errorf("check flow active capacity: %w", err)
	}
	if activeCount >= params.MaxActivePerFlow {
		// Under READ COMMITTED, a concurrent duplicate for this exact event_id may have committed
		// between Step 7 and Step 8 and filled the final quota slot; re-check dedup before returning 429.
		existing, found, recheckErr := lookupExecutionByEvent(ctx, tx, flowID, params.EventID, params.PayloadHash)
		if recheckErr != nil {
			return nil, recheckErr
		}
		if found {
			return existing, nil
		}
		return nil, domain.ErrFlowCapacityExceeded
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO executions (
			public_id, flow_id, event_id, payload_json, payload_hash,
			flow_snapshot, outbound_idempotency_key, status, attempts,
			available_at, created_at, updated_at
		) VALUES (
			?, ?, ?, ?, ?,
			?, ?, 'pending', 0,
			UTC_TIMESTAMP(3), UTC_TIMESTAMP(3), UTC_TIMESTAMP(3)
		)`,
		params.PublicID, flowID, params.EventID, params.PayloadJSON, params.PayloadHash,
		compiledSnapshot, params.PublicID,
	)
	if err != nil {
		var myErr *mysqldriver.MySQLError
		if errors.As(err, &myErr) && myErr.Number == mysqlErrDuplicateEntry {
			// Concurrent request won the unique key (flow_id, event_id); read committed winner under READ COMMITTED.
			_ = tx.Rollback()
			winner, ok, lookupErr := lookupExecutionByEvent(ctx, r.db, flowID, params.EventID, params.PayloadHash)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if ok {
				return winner, nil
			}
			return nil, fmt.Errorf("duplicate entry race resolved with no committed row: %w", err)
		}
		return nil, fmt.Errorf("insert webhook execution: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit ingest tx: %w", err)
	}

	return &domain.IngestWebhookResult{
		ExecutionID:  params.PublicID,
		Status:       domain.StatusPending,
		Deduplicated: false,
	}, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func lookupExecutionByEvent(ctx context.Context, q rowQuerier, flowID uint64, eventID, payloadHash string) (*domain.IngestWebhookResult, bool, error) {
	var publicID, existingHash, storedStatus string
	var attempts uint16
	err := q.QueryRowContext(ctx, `
		SELECT public_id, payload_hash, status, attempts
		FROM executions
		WHERE flow_id = ? AND event_id = ?`,
		flowID, eventID,
	).Scan(&publicID, &existingHash, &storedStatus, &attempts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lookup existing execution by event_id: %w", err)
	}

	if existingHash != payloadHash {
		return nil, true, domain.ErrEventIDConflict
	}
	return &domain.IngestWebhookResult{
		ExecutionID:  publicID,
		Status:       domain.DeriveExecutionStatus(storedStatus, attempts),
		Deduplicated: true,
	}, true, nil
}

// ClaimNext atomically claims one due pending execution using an id-only FOR UPDATE SKIP LOCKED query (ADR-007),
// bumps attempts, sets lease_token/lease_until from MySQL UTC_TIMESTAMP(3), and records the running attempt.
func (r *ExecutionRepository) ClaimNext(ctx context.Context, leaseToken string, leaseDuration time.Duration) (*domain.ClaimedExecution, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Select id only so MySQL uses ix_exec_ready without filesort and defers loading LONGTEXT blobs.
	var execID uint64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM executions
		WHERE status = 'pending' AND available_at <= UTC_TIMESTAMP(3)
		ORDER BY available_at, id
		LIMIT 1
		FOR UPDATE SKIP LOCKED`,
	).Scan(&execID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("claim pending execution id: %w", err)
	}

	// Fetch decision timestamp as a separate statement after row lock (SYSTEM_DESIGN §5).
	var dbNow time.Time
	if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&dbNow); err != nil {
		return nil, fmt.Errorf("read mysql UTC_TIMESTAMP(3) on claim: %w", err)
	}

	var claimed domain.ClaimedExecution
	var currentAttempts uint16
	if err := tx.QueryRowContext(ctx, `
		SELECT e.public_id, e.flow_id, f.slug, e.payload_json, e.flow_snapshot,
		       e.outbound_idempotency_key, e.attempts
		FROM executions e
		JOIN flows f ON f.id = e.flow_id
		WHERE e.id = ?`,
		execID,
	).Scan(
		&claimed.PublicID,
		&claimed.FlowID,
		&claimed.FlowSlug,
		&claimed.PayloadJSON,
		&claimed.FlowSnapshot,
		&claimed.OutboundIdempotencyKey,
		&currentAttempts,
	); err != nil {
		return nil, fmt.Errorf("load claimed execution payload: %w", err)
	}

	nextAttempt := currentAttempts + 1
	leaseUntil := dbNow.Add(leaseDuration)

	if _, err := tx.ExecContext(ctx, `
		UPDATE executions
		SET status = 'running',
		    attempts = ?,
		    lease_token = ?,
		    lease_until = ?,
		    updated_at = ?
		WHERE id = ?`,
		nextAttempt, leaseToken, leaseUntil, dbNow, execID,
	); err != nil {
		return nil, fmt.Errorf("update claimed execution: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO execution_attempts (
			execution_id, attempt_no, lease_token, status, started_at
		) VALUES (?, ?, ?, 'running', ?)`,
		execID, nextAttempt, leaseToken, dbNow,
	); err != nil {
		return nil, fmt.Errorf("insert execution attempt: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit claim tx: %w", err)
	}

	claimed.ID = execID
	claimed.AttemptNo = nextAttempt
	claimed.LeaseToken = leaseToken
	claimed.ClaimedAtDB = dbNow
	claimed.LeaseUntilDB = leaseUntil
	return &claimed, nil
}

// Finalize commits an attempt outcome only if the execution is still running with the matching lease_token
// and an unexpired lease_until > db_now (measured after acquiring the execution row lock).
func (r *ExecutionRepository) Finalize(ctx context.Context, params domain.FinalizeExecutionParams) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin finalize tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Lock execution row before execution_attempts to enforce consistent lock order.
	var lockedID uint64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM executions WHERE id = ? FOR UPDATE`,
		params.ExecutionID,
	).Scan(&lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrLostLease
		}
		return fmt.Errorf("lock execution for finalize: %w", err)
	}

	var dbNow time.Time
	if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&dbNow); err != nil {
		return fmt.Errorf("read mysql UTC_TIMESTAMP(3) on finalize: %w", err)
	}

	nextAvailableAt := dbNow
	if params.NextStatus == domain.StatusPending && params.RetryDelay > 0 {
		nextAvailableAt = dbNow.Add(params.RetryDelay)
	}

	lastErr := sql.NullString{String: params.LastError, Valid: params.LastError != ""}

	res, err := tx.ExecContext(ctx, `
		UPDATE executions
		SET status = ?,
		    available_at = ?,
		    lease_token = NULL,
		    lease_until = NULL,
		    last_error = ?,
		    updated_at = ?
		WHERE id = ?
		  AND status = 'running'
		  AND lease_token = ?
		  AND lease_until > ?`,
		params.NextStatus,
		nextAvailableAt,
		lastErr,
		dbNow,
		params.ExecutionID,
		params.LeaseToken,
		dbNow,
	)
	if err != nil {
		return fmt.Errorf("finalize execution update: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finalize execution rows affected: %w", err)
	}
	if affected == 0 {
		return domain.ErrLostLease
	}

	var httpStatus sql.NullInt32
	if params.HTTPStatus != nil {
		httpStatus = sql.NullInt32{Int32: int32(*params.HTTPStatus), Valid: true}
	}
	errCode := sql.NullString{String: params.ErrorCode, Valid: params.ErrorCode != ""}

	attRes, err := tx.ExecContext(ctx, `
		UPDATE execution_attempts
		SET status = ?,
		    http_status = ?,
		    error_code = ?,
		    finished_at = ?
		WHERE execution_id = ?
		  AND attempt_no = ?
		  AND lease_token = ?
		  AND status = 'running'`,
		params.AttemptStatus,
		httpStatus,
		errCode,
		dbNow,
		params.ExecutionID,
		params.AttemptNo,
		params.LeaseToken,
	)
	if err != nil {
		return fmt.Errorf("finalize execution_attempts update: %w", err)
	}
	attAffected, err := attRes.RowsAffected()
	if err != nil {
		return fmt.Errorf("finalize execution_attempts rows affected: %w", err)
	}
	if attAffected == 0 {
		return fmt.Errorf("active execution attempt missing for execution=%d attempt=%d", params.ExecutionID, params.AttemptNo)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit finalize tx: %w", err)
	}
	return nil
}

// RecoverExpired scans up to batchSize expired running executions with SKIP LOCKED, re-verifies lease_until <= db_now,
// closes each active attempt as lease_expired once, and either reschedules pending or moves to dead_letter without bumping attempts.
func (r *ExecutionRepository) RecoverExpired(ctx context.Context, batchSize int, decide domain.RecoveryDecisionFunc) ([]domain.RecoveredExecution, error) {
	if batchSize <= 0 {
		batchSize = 50
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin recovery tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM executions
		WHERE status = 'running' AND lease_until <= UTC_TIMESTAMP(3)
		ORDER BY lease_until, id
		LIMIT ?
		FOR UPDATE SKIP LOCKED`,
		batchSize,
	)
	if err != nil {
		return nil, fmt.Errorf("select expired execution candidates: %w", err)
	}
	var candidateIDs []uint64
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan expired execution id: %w", err)
		}
		candidateIDs = append(candidateIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate expired execution ids: %w", err)
	}
	_ = rows.Close()

	if len(candidateIDs) == 0 {
		return nil, nil
	}

	// Re-fetch db_now AFTER locking all candidate rows (SYSTEM_DESIGN §5.6).
	var dbNow time.Time
	if err := tx.QueryRowContext(ctx, `SELECT UTC_TIMESTAMP(3)`).Scan(&dbNow); err != nil {
		return nil, fmt.Errorf("read mysql UTC_TIMESTAMP(3) on recovery: %w", err)
	}

	recovered := make([]domain.RecoveredExecution, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		var (
			publicID     string
			flowSlug     string
			status       string
			attempts     uint16
			leaseToken   sql.NullString
			leaseUntil   sql.NullTime
			flowSnapshot string
		)
		if err := tx.QueryRowContext(ctx, `
			SELECT e.public_id, f.slug, e.status, e.attempts, e.lease_token, e.lease_until, e.flow_snapshot
			FROM executions e
			JOIN flows f ON f.id = e.flow_id
			WHERE e.id = ?`,
			id,
		).Scan(&publicID, &flowSlug, &status, &attempts, &leaseToken, &leaseUntil, &flowSnapshot); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, fmt.Errorf("load expired execution %d: %w", id, err)
		}

		// Re-verify status, token, and lease_until <= db_now after lock.
		if status != domain.StatusRunning || !leaseToken.Valid || !leaseUntil.Valid || leaseUntil.Time.After(dbNow) {
			continue
		}

		nextStatus, retryDelay, lastErrMsg := decide(flowSnapshot, attempts)
		nextAvailableAt := dbNow
		if nextStatus == domain.StatusPending && retryDelay > 0 {
			nextAvailableAt = dbNow.Add(retryDelay)
		}

		if _, err := tx.ExecContext(ctx, `
			UPDATE execution_attempts
			SET status = 'lease_expired',
			    error_code = ?,
			    finished_at = ?
			WHERE execution_id = ?
			  AND lease_token = ?
			  AND status = 'running'`,
			domain.CodeLeaseExpired, dbNow, id, leaseToken.String,
		); err != nil {
			return nil, fmt.Errorf("close expired attempt for execution %d: %w", id, err)
		}

		updRes, err := tx.ExecContext(ctx, `
			UPDATE executions
			SET status = ?,
			    available_at = ?,
			    lease_token = NULL,
			    lease_until = NULL,
			    last_error = ?,
			    updated_at = ?
			WHERE id = ?
			  AND status = 'running'
			  AND lease_token = ?
			  AND lease_until <= ?`,
			nextStatus,
			nextAvailableAt,
			lastErrMsg,
			dbNow,
			id,
			leaseToken.String,
			dbNow,
		)
		if err != nil {
			return nil, fmt.Errorf("update recovered execution %d: %w", id, err)
		}
		if n, _ := updRes.RowsAffected(); n > 0 {
			recovered = append(recovered, domain.RecoveredExecution{
				ExecutionID: id,
				PublicID:    publicID,
				FlowSlug:    flowSlug,
				AttemptNo:   attempts,
				NextStatus:  nextStatus,
			})
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit recovery tx: %w", err)
	}
	return recovered, nil
}

// GetQueueStats reads aggregate counts by derived status and oldest ready execution age for Prometheus gauges.
func (r *ExecutionRepository) GetQueueStats(ctx context.Context) (*domain.QueueStats, error) {
	stats := &domain.QueueStats{}

	rows, err := r.db.QueryContext(ctx, `
		SELECT
			CASE
				WHEN status = 'pending' AND attempts > 0 THEN 'retry_scheduled'
				ELSE status
			END AS derived_status,
			COUNT(*)
		FROM executions
		GROUP BY derived_status`)
	if err != nil {
		return nil, fmt.Errorf("query execution status counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var status string
		var cnt int64
		if err := rows.Scan(&status, &cnt); err != nil {
			return nil, fmt.Errorf("scan execution status count: %w", err)
		}
		switch status {
		case domain.StatusPending:
			stats.Pending = cnt
		case domain.StatusRetryScheduled:
			stats.RetryScheduled = cnt
		case domain.StatusRunning:
			stats.Running = cnt
		case domain.StatusSucceeded:
			stats.Succeeded = cnt
		case domain.StatusDeadLetter:
			stats.DeadLetter = cnt
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate execution status counts: %w", err)
	}

	var oldestAge sql.NullFloat64
	if err := r.db.QueryRowContext(ctx, `
		SELECT TIMESTAMPDIFF(MICROSECOND, MIN(available_at), UTC_TIMESTAMP(3)) / 1000000.0
		FROM executions
		WHERE status = 'pending' AND available_at <= UTC_TIMESTAMP(3)`,
	).Scan(&oldestAge); err != nil {
		return nil, fmt.Errorf("query oldest ready execution age: %w", err)
	}
	if oldestAge.Valid && oldestAge.Float64 > 0 {
		stats.OldestReadyAgeSeconds = oldestAge.Float64
	}
	return stats, nil
}
