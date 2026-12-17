package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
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

// DeleteExpiredTerminal deletes up to batchSize terminal executions (succeeded, dead_letter)
// whose updated_at is older than retentionDays using MySQL UTC_TIMESTAMP(3) (ADR-009).
// Pending and running rows are never touched; attempts cascade and child replay refs become NULL.
func (r *ExecutionRepository) DeleteExpiredTerminal(ctx context.Context, retentionDays, batchSize int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	if batchSize <= 0 {
		batchSize = 500
	}

	res, err := r.db.ExecContext(ctx, `
		DELETE FROM executions
		WHERE status IN ('succeeded', 'dead_letter')
		  AND updated_at < DATE_SUB(UTC_TIMESTAMP(3), INTERVAL ? DAY)
		ORDER BY updated_at, id
		LIMIT ?`,
		retentionDays, batchSize,
	)
	if err != nil {
		return 0, fmt.Errorf("delete expired terminal executions: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("retention rows affected: %w", err)
	}
	return affected, nil
}

// ListExecutions queries compact execution summaries with optional flow, status (including derived retry_scheduled),
// and event_id filters ordered by created_at DESC, id DESC.
func (r *ExecutionRepository) ListExecutions(ctx context.Context, filter domain.ExecutionListFilter) (*domain.ExecutionListResult, error) {
	var where strings.Builder
	args := make([]any, 0, 4)
	where.WriteString(" WHERE 1=1")

	if filter.FlowSlug != "" {
		var flowID uint64
		err := r.db.QueryRowContext(ctx, `SELECT id FROM flows WHERE slug = ?`, filter.FlowSlug).Scan(&flowID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// ADR-009: unknown flow slug filter returns 200 with empty list.
				return &domain.ExecutionListResult{
					Items: []domain.ExecutionSummary{},
					Total: 0,
				}, nil
			}
			return nil, fmt.Errorf("lookup flow slug for execution list: %w", err)
		}
		where.WriteString(" AND e.flow_id = ?")
		args = append(args, flowID)
	}

	switch filter.Status {
	case "":
	case domain.StatusPending:
		where.WriteString(" AND e.status = 'pending' AND e.attempts = 0")
	case domain.StatusRetryScheduled:
		where.WriteString(" AND e.status = 'pending' AND e.attempts > 0")
	case domain.StatusRunning, domain.StatusSucceeded, domain.StatusDeadLetter:
		where.WriteString(" AND e.status = ?")
		args = append(args, filter.Status)
	default:
		return nil, fmt.Errorf("unsupported execution status filter %q", filter.Status)
	}

	if filter.EventID != "" {
		where.WriteString(" AND e.event_id = ?")
		args = append(args, filter.EventID)
	}

	var countQuery strings.Builder
	countQuery.WriteString("SELECT COUNT(*) FROM executions e")
	countQuery.WriteString(where.String())

	var total int64
	if err := r.db.QueryRowContext(ctx, countQuery.String(), args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count executions: %w", err)
	}
	if total == 0 {
		return &domain.ExecutionListResult{
			Items: []domain.ExecutionSummary{},
			Total: 0,
		}, nil
	}

	var listQuery strings.Builder
	listQuery.WriteString("SELECT e.public_id, f.slug, e.status, e.attempts, e.created_at, e.updated_at FROM executions e JOIN flows f ON f.id = e.flow_id")
	listQuery.WriteString(where.String())
	listQuery.WriteString(" ORDER BY e.created_at DESC, e.id DESC LIMIT ? OFFSET ?")

	offset := (filter.Page - 1) * filter.Limit
	listArgs := append(append([]any(nil), args...), filter.Limit, offset)

	rows, err := r.db.QueryContext(ctx, listQuery.String(), listArgs...)
	if err != nil {
		return nil, fmt.Errorf("list executions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]domain.ExecutionSummary, 0, filter.Limit)
	for rows.Next() {
		var (
			item         domain.ExecutionSummary
			storedStatus string
		)
		if err := rows.Scan(
			&item.ExecutionID,
			&item.FlowSlug,
			&storedStatus,
			&item.Attempts,
			&item.CreatedAt,
			&item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan execution summary: %w", err)
		}
		item.Status = domain.DeriveExecutionStatus(storedStatus, item.Attempts)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate execution summaries: %w", err)
	}

	return &domain.ExecutionListResult{
		Items: items,
		Total: total,
	}, nil
}

// GetExecutionDetail fetches one execution by public_id (with self-join parent public_id) and its attempt history.
func (r *ExecutionRepository) GetExecutionDetail(ctx context.Context, publicID string) (*domain.ExecutionDetail, error) {
	var (
		internalID   uint64
		storedStatus string
		lastErr      sql.NullString
		replayedFrom sql.NullString
		detail       domain.ExecutionDetail
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT e.id, e.public_id, f.slug, e.status, e.attempts, e.last_error,
		       p.public_id AS replayed_from_public_id, e.created_at, e.updated_at
		FROM executions e
		JOIN flows f ON f.id = e.flow_id
		LEFT JOIN executions p ON p.id = e.replayed_from_id
		WHERE e.public_id = ?`,
		publicID,
	).Scan(
		&internalID,
		&detail.ExecutionID,
		&detail.FlowSlug,
		&storedStatus,
		&detail.Attempts,
		&lastErr,
		&replayedFrom,
		&detail.CreatedAt,
		&detail.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrExecutionNotFound
		}
		return nil, fmt.Errorf("get execution detail: %w", err)
	}

	detail.Status = domain.DeriveExecutionStatus(storedStatus, detail.Attempts)
	if lastErr.Valid {
		v := lastErr.String
		detail.LastError = &v
	}
	if replayedFrom.Valid {
		v := replayedFrom.String
		detail.ReplayedFromID = &v
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT attempt_no, status, http_status, error_code, started_at, finished_at
		FROM execution_attempts
		WHERE execution_id = ?
		ORDER BY attempt_no ASC`,
		internalID,
	)
	if err != nil {
		return nil, fmt.Errorf("list execution attempts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	detail.AttemptHistory = make([]domain.AttemptHistoryItem, 0)
	for rows.Next() {
		var (
			att        domain.AttemptHistoryItem
			httpStatus sql.NullInt32
			errCode    sql.NullString
			finishedAt sql.NullTime
		)
		if err := rows.Scan(
			&att.Attempt,
			&att.Status,
			&httpStatus,
			&errCode,
			&att.StartedAt,
			&finishedAt,
		); err != nil {
			return nil, fmt.Errorf("scan execution attempt: %w", err)
		}
		if httpStatus.Valid && httpStatus.Int32 >= 0 && httpStatus.Int32 <= math.MaxUint16 {
			v := uint16(httpStatus.Int32)
			att.HTTPStatus = &v
		}
		if errCode.Valid {
			v := errCode.String
			att.ErrorCode = &v
		}
		if finishedAt.Valid {
			t := finishedAt.Time
			att.FinishedAt = &t
		}
		detail.AttemptHistory = append(detail.AttemptHistory, att)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate execution attempts: %w", err)
	}

	return &detail, nil
}

// ReplayExecution creates a new pending execution from a dead_letter source (ADR-008),
// deduplicating by (replayed_from_id, replay_request_key) before checking soft per-flow capacity.
func (r *ExecutionRepository) ReplayExecution(ctx context.Context, params domain.ReplayExecutionParams) (*domain.ReplayExecutionResult, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin replay tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		sourceID            uint64
		sourcePublicID      string
		flowID              uint64
		flowSlug            string
		sourceStatus        string
		payloadJSON         string
		payloadHash         string
		sourceSnapshot      string
		outboundKey         string
		currentCompiledFlow string
	)
	err = tx.QueryRowContext(ctx, `
		SELECT e.id, e.public_id, e.flow_id, f.slug, e.status, e.payload_json,
		       e.payload_hash, e.flow_snapshot, e.outbound_idempotency_key,
		       f.compiled_definition_json
		FROM executions e
		JOIN flows f ON f.id = e.flow_id
		WHERE e.public_id = ?`,
		params.SourcePublicID,
	).Scan(
		&sourceID,
		&sourcePublicID,
		&flowID,
		&flowSlug,
		&sourceStatus,
		&payloadJSON,
		&payloadHash,
		&sourceSnapshot,
		&outboundKey,
		&currentCompiledFlow,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrExecutionNotFound
		}
		return nil, fmt.Errorf("lookup source execution for replay: %w", err)
	}

	if sourceStatus != domain.StatusDeadLetter {
		return nil, domain.ErrReplayNotAllowed
	}

	// Dedup check precedes soft per-flow quota so retries of committed replays still return 202 (ADR-008).
	existing, found, err := lookupExecutionByReplayKey(ctx, tx, sourceID, sourcePublicID, flowSlug, params.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	if found {
		return existing, nil
	}

	// Soft active capacity probe on source flow without locking the flow row (ADR-007).
	var activeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM (
			SELECT 1 FROM executions
			WHERE flow_id = ? AND status IN ('pending', 'running')
			LIMIT ?
		) AS t`,
		flowID, params.MaxActivePerFlow,
	).Scan(&activeCount); err != nil {
		return nil, fmt.Errorf("check flow active capacity for replay: %w", err)
	}
	if activeCount >= params.MaxActivePerFlow {
		// Re-check dedup under READ COMMITTED in case a concurrent duplicate filled the final quota slot.
		existing, found, recheckErr := lookupExecutionByReplayKey(ctx, tx, sourceID, sourcePublicID, flowSlug, params.IdempotencyKey)
		if recheckErr != nil {
			return nil, recheckErr
		}
		if found {
			return existing, nil
		}
		return nil, domain.ErrFlowCapacityExceeded
	}

	snapshot := sourceSnapshot
	if params.UseCurrentFlow {
		snapshot = currentCompiledFlow
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO executions (
			public_id, flow_id, event_id, payload_json, payload_hash,
			flow_snapshot, outbound_idempotency_key, replayed_from_id,
			replay_request_key, status, attempts, available_at, created_at, updated_at
		) VALUES (
			?, ?, NULL, ?, ?,
			?, ?, ?,
			?, 'pending', 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3), UTC_TIMESTAMP(3)
		)`,
		params.NewPublicID,
		flowID,
		payloadJSON,
		payloadHash,
		snapshot,
		outboundKey,
		sourceID,
		params.IdempotencyKey,
	)
	if err != nil {
		var myErr *mysqldriver.MySQLError
		if errors.As(err, &myErr) && myErr.Number == mysqlErrDuplicateEntry {
			_ = tx.Rollback()
			winner, ok, lookupErr := lookupExecutionByReplayKey(ctx, r.db, sourceID, sourcePublicID, flowSlug, params.IdempotencyKey)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if ok {
				return winner, nil
			}
			return nil, fmt.Errorf("duplicate replay key race resolved with no committed row: %w", err)
		}
		return nil, fmt.Errorf("insert replay execution: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit replay tx: %w", err)
	}

	return &domain.ReplayExecutionResult{
		ExecutionID:    params.NewPublicID,
		ReplayedFromID: sourcePublicID,
		FlowSlug:       flowSlug,
		Status:         domain.StatusPending,
		Deduplicated:   false,
	}, nil
}

func lookupExecutionByReplayKey(
	ctx context.Context,
	q rowQuerier,
	sourceID uint64,
	sourcePublicID, flowSlug, replayKey string,
) (*domain.ReplayExecutionResult, bool, error) {
	var (
		publicID     string
		storedStatus string
		attempts     uint16
	)
	err := q.QueryRowContext(ctx, `
		SELECT public_id, status, attempts
		FROM executions
		WHERE replayed_from_id = ? AND replay_request_key = ?`,
		sourceID, replayKey,
	).Scan(&publicID, &storedStatus, &attempts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lookup existing replay execution: %w", err)
	}
	return &domain.ReplayExecutionResult{
		ExecutionID:    publicID,
		ReplayedFromID: sourcePublicID,
		FlowSlug:       flowSlug,
		Status:         domain.DeriveExecutionStatus(storedStatus, attempts),
		Deduplicated:   true,
	}, true, nil
}
