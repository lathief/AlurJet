package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	mysqldriver "github.com/go-sql-driver/mysql"

	"github.com/lathief/AlurJet/internal/domain"
)

const mysqlErrDuplicateEntry = 1062

// FlowRepository persists flows in MySQL.
type FlowRepository struct {
	db *sql.DB
}

// NewFlowRepository constructs a FlowRepository backed by sql.DB.
func NewFlowRepository(db *sql.DB) *FlowRepository {
	return &FlowRepository{db: db}
}

// Create inserts a new flow with MySQL UTC timestamps in a single transaction.
func (r *FlowRepository) Create(ctx context.Context, flow *domain.Flow) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create flow tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO flows (slug, name, definition_yaml, compiled_definition_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		flow.Slug, flow.Name, flow.DefinitionYAML, flow.CompiledDefinitionJSON,
	)
	if err != nil {
		var myErr *mysqldriver.MySQLError
		if errors.As(err, &myErr) && myErr.Number == mysqlErrDuplicateEntry {
			return domain.ErrFlowSlugConflict
		}
		return fmt.Errorf("insert flow: %w", err)
	}

	lastID, err := res.LastInsertId()
	if err != nil || lastID < 0 {
		return fmt.Errorf("read inserted flow id: %w", err)
	}
	flow.ID = uint64(lastID)

	if err := tx.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM flows WHERE id = ?`,
		flow.ID,
	).Scan(&flow.CreatedAt, &flow.UpdatedAt); err != nil {
		return fmt.Errorf("select inserted flow timestamps: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create flow tx: %w", err)
	}
	return nil
}

// GetBySlug loads a flow by its unique case-sensitive slug.
func (r *FlowRepository) GetBySlug(ctx context.Context, slug string) (*domain.Flow, error) {
	var f domain.Flow
	err := r.db.QueryRowContext(ctx, `
		SELECT id, slug, name, definition_yaml, compiled_definition_json, created_at, updated_at
		FROM flows
		WHERE slug = ?`,
		slug,
	).Scan(&f.ID, &f.Slug, &f.Name, &f.DefinitionYAML, &f.CompiledDefinitionJSON, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrFlowNotFound
		}
		return nil, fmt.Errorf("get flow by slug: %w", err)
	}
	return &f, nil
}

// List returns paginated flow summaries ordered by created_at DESC, id DESC.
func (r *FlowRepository) List(ctx context.Context, page, limit int) (*domain.FlowListResult, error) {
	var total int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flows`).Scan(&total); err != nil {
		return nil, fmt.Errorf("count flows: %w", err)
	}

	offset := (page - 1) * limit
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, slug, name, created_at, updated_at
		FROM flows
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, fmt.Errorf("list flows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]domain.FlowSummary, 0)
	for rows.Next() {
		var s domain.FlowSummary
		if err := rows.Scan(&s.ID, &s.Slug, &s.Name, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan flow summary: %w", err)
		}
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate flow summaries: %w", err)
	}

	return &domain.FlowListResult{
		Items: items,
		Total: total,
	}, nil
}

// UpdateBySlug replaces a flow's YAML and compiled definition in a single transaction,
// explicitly setting updated_at = UTC_TIMESTAMP(3).
func (r *FlowRepository) UpdateBySlug(ctx context.Context, flow *domain.Flow) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update flow tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existingID uint64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM flows WHERE slug = ? FOR UPDATE`,
		flow.Slug,
	).Scan(&existingID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrFlowNotFound
		}
		return fmt.Errorf("lock flow for update: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE flows
		SET name = ?, definition_yaml = ?, compiled_definition_json = ?, updated_at = UTC_TIMESTAMP(3)
		WHERE id = ?`,
		flow.Name, flow.DefinitionYAML, flow.CompiledDefinitionJSON, existingID,
	); err != nil {
		return fmt.Errorf("update flow: %w", err)
	}

	flow.ID = existingID
	if err := tx.QueryRowContext(ctx,
		`SELECT created_at, updated_at FROM flows WHERE id = ?`,
		existingID,
	).Scan(&flow.CreatedAt, &flow.UpdatedAt); err != nil {
		return fmt.Errorf("select updated flow timestamps: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update flow tx: %w", err)
	}
	return nil
}
