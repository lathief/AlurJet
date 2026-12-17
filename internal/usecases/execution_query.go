package usecases

import (
	"context"
	"errors"
	"net/http"

	"github.com/lathief/AlurJet/internal/domain"
)

// ExecutionUsecase orchestrates execution list, detail, and replay operations for the management API.
type ExecutionUsecase struct {
	repo             domain.ExecutionManagementRepository
	maxActivePerFlow int
	newUUID          func() (string, error)
}

// NewExecutionUsecase constructs an ExecutionUsecase.
func NewExecutionUsecase(repo domain.ExecutionManagementRepository, maxActivePerFlow int) *ExecutionUsecase {
	return &ExecutionUsecase{
		repo:             repo,
		maxActivePerFlow: maxActivePerFlow,
		newUUID:          domain.NewUUIDv4,
	}
}

// ListExecutions validates filters and returns a paginated list of compact execution summaries.
func (u *ExecutionUsecase) ListExecutions(ctx context.Context, filter domain.ExecutionListFilter) (*domain.ExecutionListResult, error) {
	if filter.Page < 1 {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "page must be an integer >= 1", nil)
	}
	if filter.Limit < 1 || filter.Limit > 100 {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "limit must be an integer between 1 and 100", nil)
	}
	if filter.Status != "" && !domain.IsValidExecutionStatusFilter(filter.Status) {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "status must be one of pending, running, retry_scheduled, succeeded, dead_letter", nil)
	}

	res, err := u.repo.ListExecutions(ctx, filter)
	if err != nil {
		return nil, domain.InternalError(err)
	}
	return res, nil
}

// GetExecution validates the public UUID and returns non-sensitive execution detail and attempt history.
func (u *ExecutionUsecase) GetExecution(ctx context.Context, publicID string) (*domain.ExecutionDetail, error) {
	if !domain.IsValidUUID(publicID) {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "execution id must be a valid UUID", nil)
	}

	detail, err := u.repo.GetExecutionDetail(ctx, publicID)
	if err != nil {
		if errors.Is(err, domain.ErrExecutionNotFound) {
			return nil, domain.NewAppError(http.StatusNotFound, domain.CodeExecutionNotFound, "execution not found", err)
		}
		return nil, domain.InternalError(err)
	}
	return detail, nil
}

// ReplayExecution validates replay inputs and enqueues or deduplicates a replay from a dead_letter execution (ADR-008).
func (u *ExecutionUsecase) ReplayExecution(ctx context.Context, sourcePublicID, idempotencyKey string, useCurrentFlow bool) (*domain.ReplayExecutionResult, error) {
	if !domain.IsValidUUID(sourcePublicID) {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "execution id must be a valid UUID", nil)
	}
	if !ValidateEventID(idempotencyKey) {
		return nil, domain.NewAppError(
			http.StatusBadRequest,
			domain.CodeInvalidIdempotencyKey,
			"Idempotency-Key must be 1-128 printable ASCII characters without spaces",
			nil,
		)
	}

	newPublicID, err := u.newUUID()
	if err != nil {
		return nil, domain.InternalError(err)
	}

	res, err := u.repo.ReplayExecution(ctx, domain.ReplayExecutionParams{
		SourcePublicID:   sourcePublicID,
		NewPublicID:      newPublicID,
		IdempotencyKey:   idempotencyKey,
		UseCurrentFlow:   useCurrentFlow,
		MaxActivePerFlow: u.maxActivePerFlow,
	})
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrExecutionNotFound):
			return nil, domain.NewAppError(http.StatusNotFound, domain.CodeExecutionNotFound, "execution not found", err)
		case errors.Is(err, domain.ErrReplayNotAllowed):
			return nil, domain.NewAppError(http.StatusConflict, domain.CodeReplayNotAllowed, "only dead_letter executions can be replayed", err)
		case errors.Is(err, domain.ErrFlowCapacityExceeded):
			return nil, domain.NewAppError(http.StatusTooManyRequests, domain.CodeFlowCapacityExceeded, "flow active execution capacity exceeded", err)
		default:
			return nil, domain.InternalError(err)
		}
	}

	return res, nil
}
