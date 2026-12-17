package controllers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/usecases"
)

type fakeExecMgmtRepo struct {
	listFn   func(ctx context.Context, filter domain.ExecutionListFilter) (*domain.ExecutionListResult, error)
	detailFn func(ctx context.Context, publicID string) (*domain.ExecutionDetail, error)
	replayFn func(ctx context.Context, params domain.ReplayExecutionParams) (*domain.ReplayExecutionResult, error)
}

func (f *fakeExecMgmtRepo) ListExecutions(ctx context.Context, filter domain.ExecutionListFilter) (*domain.ExecutionListResult, error) {
	if f.listFn != nil {
		return f.listFn(ctx, filter)
	}
	return &domain.ExecutionListResult{Items: []domain.ExecutionSummary{}, Total: 0}, nil
}

func (f *fakeExecMgmtRepo) GetExecutionDetail(ctx context.Context, publicID string) (*domain.ExecutionDetail, error) {
	if f.detailFn != nil {
		return f.detailFn(ctx, publicID)
	}
	return nil, domain.ErrExecutionNotFound
}

func (f *fakeExecMgmtRepo) ReplayExecution(ctx context.Context, params domain.ReplayExecutionParams) (*domain.ReplayExecutionResult, error) {
	if f.replayFn != nil {
		return f.replayFn(ctx, params)
	}
	return nil, domain.ErrExecutionNotFound
}

func TestExecutionController_Endpoints(t *testing.T) {
	adminHeaderVal := strings.Repeat("k", 32)
	const (
		sourceID = "550e8400-e29b-41d4-a716-446655440000"
		replayID = "660e8400-e29b-41d4-a716-446655440111"
	)

	ts := time.Date(2026, 12, 17, 10, 0, 0, 123000000, time.UTC)
	http503 := uint16(503)
	errCode := domain.CodeTargetStatusRetryable
	lastErr := "TARGET_STATUS_RETRYABLE: target returned 503"

	var lastFilter domain.ExecutionListFilter
	var lastReplayParams domain.ReplayExecutionParams
	repo := &fakeExecMgmtRepo{
		listFn: func(_ context.Context, filter domain.ExecutionListFilter) (*domain.ExecutionListResult, error) {
			lastFilter = filter
			if filter.FlowSlug == "tidak-ada" {
				return &domain.ExecutionListResult{Items: []domain.ExecutionSummary{}, Total: 0}, nil
			}
			return &domain.ExecutionListResult{
				Items: []domain.ExecutionSummary{
					{
						ExecutionID: sourceID,
						FlowSlug:    "order-to-api",
						Status:      domain.StatusRetryScheduled,
						Attempts:    1,
						CreatedAt:   ts,
						UpdatedAt:   ts.Add(2 * time.Second),
					},
				},
				Total: 1,
			}, nil
		},
		detailFn: func(_ context.Context, publicID string) (*domain.ExecutionDetail, error) {
			if publicID != sourceID {
				return nil, domain.ErrExecutionNotFound
			}
			fin := ts.Add(1500 * time.Millisecond)
			return &domain.ExecutionDetail{
				ExecutionID:    sourceID,
				FlowSlug:       "order-to-api",
				Status:         domain.StatusRetryScheduled,
				Attempts:       1,
				LastError:      &lastErr,
				ReplayedFromID: nil,
				CreatedAt:      ts,
				UpdatedAt:      ts.Add(2 * time.Second),
				AttemptHistory: []domain.AttemptHistoryItem{
					{
						Attempt:    1,
						Status:     domain.AttemptStatusFailed,
						HTTPStatus: &http503,
						ErrorCode:  &errCode,
						StartedAt:  ts.Add(time.Second),
						FinishedAt: &fin,
					},
				},
			}, nil
		},
		replayFn: func(_ context.Context, params domain.ReplayExecutionParams) (*domain.ReplayExecutionResult, error) {
			lastReplayParams = params
			if params.IdempotencyKey == "quota-full" {
				return nil, domain.ErrFlowCapacityExceeded
			}
			if params.IdempotencyKey == "not-dead" {
				return nil, domain.ErrReplayNotAllowed
			}
			return &domain.ReplayExecutionResult{
				ExecutionID:    replayID,
				ReplayedFromID: sourceID,
				FlowSlug:       "order-to-api",
				Status:         domain.StatusPending,
			}, nil
		},
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	app := NewServer(ServerDeps{
		Logger:      logger,
		ExecutionUC: usecases.NewExecutionUsecase(repo, 250),
		AdminAPIKey: adminHeaderVal,
	})

	doReq := func(method, target string, headers map[string]string) (*http.Response, []byte) {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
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

	auth := map[string]string{"Authorization": "Bearer " + adminHeaderVal}

	// 1. Unauthorized without admin token.
	resp, _ := doReq(http.MethodGet, "/api/v1/executions", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", resp.StatusCode)
	}

	// 2. List with filters + pagination + X-Request-ID.
	resp, body := doReq(http.MethodGet, "/api/v1/executions?flow=order-to-api&status=retry_scheduled&event_id=evt-1&page=1&limit=10", auth)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 list, got %d: %s", resp.StatusCode, string(body))
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Fatalf("expected X-Request-ID header on response")
	}
	if lastFilter.FlowSlug != "order-to-api" || lastFilter.Status != "retry_scheduled" || lastFilter.EventID != "evt-1" || lastFilter.Page != 1 || lastFilter.Limit != 10 {
		t.Fatalf("unexpected filter passed to repo: %+v", lastFilter)
	}
	if !strings.Contains(string(body), `"execution_id":"`+sourceID+`"`) || !strings.Contains(string(body), `"total":1`) {
		t.Fatalf("unexpected list response: %s", string(body))
	}

	// 3. Unknown flow slug returns 200 with empty array (ADR-009).
	resp, body = doReq(http.MethodGet, "/api/v1/executions?flow=tidak-ada", auth)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"data":[]`) || !strings.Contains(string(body), `"total":0`) {
		t.Fatalf("expected 200 empty data for unknown flow, got %d: %s", resp.StatusCode, string(body))
	}

	// 4. Invalid query parameters -> 400 INVALID_PARAMETER.
	for _, bad := range []string{
		"/api/v1/executions?page=0",
		"/api/v1/executions?limit=101",
		"/api/v1/executions?status=unknown",
		"/api/v1/executions/not-a-uuid",
	} {
		resp, body = doReq(http.MethodGet, bad, auth)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), domain.CodeInvalidParameter) {
			t.Fatalf("%s: expected 400 INVALID_PARAMETER, got %d: %s", bad, resp.StatusCode, string(body))
		}
	}

	// 5. Detail endpoint returns exact nullable fields & attempt_history.
	resp, body = doReq(http.MethodGet, "/api/v1/executions/"+sourceID, auth)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 detail, got %d: %s", resp.StatusCode, string(body))
	}
	var detailEnv struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &detailEnv); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if _, hasNullParent := detailEnv.Data["replayed_from_id"]; !hasNullParent || detailEnv.Data["replayed_from_id"] != nil {
		t.Fatalf("expected explicit replayed_from_id: null, got %s", string(body))
	}
	if detailEnv.Data["created_at"] != "2026-12-17T10:00:00.123Z" {
		t.Fatalf("unexpected created_at format: %v", detailEnv.Data["created_at"])
	}

	// 6. Detail not found -> 404 EXECUTION_NOT_FOUND.
	resp, body = doReq(http.MethodGet, "/api/v1/executions/770e8400-e29b-41d4-a716-446655440999", auth)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), domain.CodeExecutionNotFound) {
		t.Fatalf("expected 404 EXECUTION_NOT_FOUND, got %d: %s", resp.StatusCode, string(body))
	}

	// 7. Replay validation errors.
	resp, body = doReq(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=abc", map[string]string{
		"Authorization":   "Bearer " + adminHeaderVal,
		"Idempotency-Key": "rk-1",
	})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), domain.CodeInvalidParameter) {
		t.Fatalf("expected 400 INVALID_PARAMETER for use_current_flow=abc, got %d: %s", resp.StatusCode, string(body))
	}

	resp, body = doReq(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay", auth)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), domain.CodeInvalidIdempotencyKey) {
		t.Fatalf("expected 400 INVALID_IDEMPOTENCY_KEY, got %d: %s", resp.StatusCode, string(body))
	}

	// 8. Replay 409 REPLAY_NOT_ALLOWED and 429 FLOW_CAPACITY_EXCEEDED with Retry-After: 5.
	resp, body = doReq(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay", map[string]string{
		"Authorization":   "Bearer " + adminHeaderVal,
		"Idempotency-Key": "not-dead",
	})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), domain.CodeReplayNotAllowed) {
		t.Fatalf("expected 409 REPLAY_NOT_ALLOWED, got %d: %s", resp.StatusCode, string(body))
	}

	resp, body = doReq(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay", map[string]string{
		"Authorization":   "Bearer " + adminHeaderVal,
		"Idempotency-Key": "quota-full",
	})
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "5" || !strings.Contains(string(body), domain.CodeFlowCapacityExceeded) {
		t.Fatalf("expected 429 + Retry-After: 5, got %d Retry-After=%q: %s", resp.StatusCode, resp.Header.Get("Retry-After"), string(body))
	}

	// 9. Replay 202 Accepted with use_current_flow=true.
	resp, body = doReq(http.MethodPost, "/api/v1/executions/"+sourceID+"/replay?use_current_flow=true", map[string]string{
		"Authorization":   "Bearer " + adminHeaderVal,
		"Idempotency-Key": "rk-ok",
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 replay, got %d: %s", resp.StatusCode, string(body))
	}
	if !lastReplayParams.UseCurrentFlow || lastReplayParams.IdempotencyKey != "rk-ok" {
		t.Fatalf("unexpected replay params: %+v", lastReplayParams)
	}
	if !strings.Contains(string(body), `"replayed_from_id":"`+sourceID+`"`) || !strings.Contains(string(body), `"status":"pending"`) {
		t.Fatalf("unexpected replay body: %s", string(body))
	}
}
