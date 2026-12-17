package usecases

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
)

type stubExecMgmtRepo struct {
	listFilter   domain.ExecutionListFilter
	listRes      *domain.ExecutionListResult
	listErr      error
	detailRes    *domain.ExecutionDetail
	detailErr    error
	replayParams domain.ReplayExecutionParams
	replayRes    *domain.ReplayExecutionResult
	replayErr    error
}

func (s *stubExecMgmtRepo) ListExecutions(_ context.Context, filter domain.ExecutionListFilter) (*domain.ExecutionListResult, error) {
	s.listFilter = filter
	return s.listRes, s.listErr
}

func (s *stubExecMgmtRepo) GetExecutionDetail(_ context.Context, _ string) (*domain.ExecutionDetail, error) {
	return s.detailRes, s.detailErr
}

func (s *stubExecMgmtRepo) ReplayExecution(_ context.Context, params domain.ReplayExecutionParams) (*domain.ReplayExecutionResult, error) {
	s.replayParams = params
	return s.replayRes, s.replayErr
}

func TestExecutionUsecase_ListExecutions(t *testing.T) {
	repo := &stubExecMgmtRepo{
		listRes: &domain.ExecutionListResult{Items: []domain.ExecutionSummary{}, Total: 0},
	}
	uc := NewExecutionUsecase(repo, 250)

	tests := []struct {
		name       string
		filter     domain.ExecutionListFilter
		wantStatus int
		wantCode   string
	}{
		{"valid empty filters", domain.ExecutionListFilter{Page: 1, Limit: 20}, 0, ""},
		{"valid retry_scheduled filter", domain.ExecutionListFilter{Status: domain.StatusRetryScheduled, Page: 2, Limit: 50}, 0, ""},
		{"invalid page 0", domain.ExecutionListFilter{Page: 0, Limit: 20}, http.StatusBadRequest, domain.CodeInvalidParameter},
		{"invalid limit 0", domain.ExecutionListFilter{Page: 1, Limit: 0}, http.StatusBadRequest, domain.CodeInvalidParameter},
		{"invalid limit 101", domain.ExecutionListFilter{Page: 1, Limit: 101}, http.StatusBadRequest, domain.CodeInvalidParameter},
		{"invalid status", domain.ExecutionListFilter{Status: "unknown", Page: 1, Limit: 20}, http.StatusBadRequest, domain.CodeInvalidParameter},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := uc.ListExecutions(context.Background(), tc.filter)
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var appErr *domain.AppError
			if !errors.As(err, &appErr) || appErr.HTTPStatus != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("got err=%v, want %d %s", err, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

func TestExecutionUsecase_GetExecution(t *testing.T) {
	const validID = "550e8400-e29b-41d4-a716-446655440000"

	t.Run("invalid uuid returns 400", func(t *testing.T) {
		uc := NewExecutionUsecase(&stubExecMgmtRepo{}, 250)
		_, err := uc.GetExecution(context.Background(), "not-a-uuid")
		var appErr *domain.AppError
		if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusBadRequest || appErr.Code != domain.CodeInvalidParameter {
			t.Fatalf("expected 400 INVALID_PARAMETER, got %v", err)
		}
	})

	t.Run("not found returns 404", func(t *testing.T) {
		uc := NewExecutionUsecase(&stubExecMgmtRepo{detailErr: domain.ErrExecutionNotFound}, 250)
		_, err := uc.GetExecution(context.Background(), validID)
		var appErr *domain.AppError
		if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusNotFound || appErr.Code != domain.CodeExecutionNotFound {
			t.Fatalf("expected 404 EXECUTION_NOT_FOUND, got %v", err)
		}
	})

	t.Run("valid returns detail", func(t *testing.T) {
		want := &domain.ExecutionDetail{ExecutionID: validID, Status: domain.StatusSucceeded}
		uc := NewExecutionUsecase(&stubExecMgmtRepo{detailRes: want}, 250)
		got, err := uc.GetExecution(context.Background(), validID)
		if err != nil || got.ExecutionID != validID {
			t.Fatalf("got=%+v err=%v", got, err)
		}
	})
}

func TestExecutionUsecase_ReplayExecution(t *testing.T) {
	const (
		sourceID = "550e8400-e29b-41d4-a716-446655440000"
		replayID = "660e8400-e29b-41d4-a716-446655440111"
	)

	tests := []struct {
		name           string
		sourceID       string
		idemKey        string
		useCurrentFlow bool
		repoErr        error
		wantStatus     int
		wantCode       string
	}{
		{"invalid uuid", "bad-id", "replay-1", false, nil, http.StatusBadRequest, domain.CodeInvalidParameter},
		{"missing idempotency key", sourceID, "", false, nil, http.StatusBadRequest, domain.CodeInvalidIdempotencyKey},
		{"space in idempotency key", sourceID, "bad key", false, nil, http.StatusBadRequest, domain.CodeInvalidIdempotencyKey},
		{"source not found", sourceID, "replay-1", false, domain.ErrExecutionNotFound, http.StatusNotFound, domain.CodeExecutionNotFound},
		{"source not dead_letter", sourceID, "replay-1", false, domain.ErrReplayNotAllowed, http.StatusConflict, domain.CodeReplayNotAllowed},
		{"capacity exceeded", sourceID, "replay-1", false, domain.ErrFlowCapacityExceeded, http.StatusTooManyRequests, domain.CodeFlowCapacityExceeded},
		{"success with use_current_flow=true", sourceID, "replay-2", true, nil, 0, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &stubExecMgmtRepo{
				replayRes: &domain.ReplayExecutionResult{
					ExecutionID:    replayID,
					ReplayedFromID: sourceID,
					FlowSlug:       "order-to-api",
					Status:         domain.StatusPending,
				},
				replayErr: tc.repoErr,
			}
			uc := NewExecutionUsecase(repo, 250)
			uc.newUUID = func() (string, error) { return replayID, nil }

			res, err := uc.ReplayExecution(context.Background(), tc.sourceID, tc.idemKey, tc.useCurrentFlow)
			if tc.wantStatus == 0 {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if res.ExecutionID != replayID || !repo.replayParams.UseCurrentFlow || repo.replayParams.NewPublicID != replayID {
					t.Fatalf("unexpected replay result/params: res=%+v params=%+v", res, repo.replayParams)
				}
				return
			}
			var appErr *domain.AppError
			if !errors.As(err, &appErr) || appErr.HTTPStatus != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("got err=%v, want %d %s", err, tc.wantStatus, tc.wantCode)
			}
		})
	}
}
