package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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
