package usecases

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	httpconnector "github.com/lathief/AlurJet/internal/connectors/http"
	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

type stubWorkerRepo struct {
	finalizeParams domain.FinalizeExecutionParams
	finalizeErr    error
	finalizeCalled bool
}

func (s *stubWorkerRepo) ClaimNext(_ context.Context, _ string, _ time.Duration) (*domain.ClaimedExecution, error) {
	return nil, nil
}

func (s *stubWorkerRepo) Finalize(_ context.Context, params domain.FinalizeExecutionParams) error {
	s.finalizeCalled = true
	s.finalizeParams = params
	return s.finalizeErr
}

func (s *stubWorkerRepo) RecoverExpired(_ context.Context, _ int, _ domain.RecoveryDecisionFunc) ([]domain.RecoveredExecution, error) {
	return nil, nil
}

func (s *stubWorkerRepo) GetQueueStats(_ context.Context) (*domain.QueueStats, error) {
	return &domain.QueueStats{}, nil
}

func (s *stubWorkerRepo) DeleteExpiredTerminal(_ context.Context, _, _ int) (int64, error) {
	return 0, nil
}

type stubDispatcher struct {
	called bool
	req    httpconnector.DispatchRequest
	res    httpconnector.DispatchResult
}

func (s *stubDispatcher) Dispatch(_ context.Context, req httpconnector.DispatchRequest) httpconnector.DispatchResult {
	s.called = true
	s.req = req
	return s.res
}

func mustSnapshotJSON(t *testing.T, f engine.CompiledFlow) string {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	return string(b)
}

func TestComputeBackoff(t *testing.T) {
	zeroJitter := func() float64 { return 0 }
	minJitter := func() float64 { return -1 }
	maxJitter := func() float64 { return 1 }

	tests := []struct {
		name      string
		initial   time.Duration
		attemptNo uint16
		jitter    JitterFunc
		want      time.Duration
	}{
		{"attempt 1 no jitter", 2 * time.Second, 1, zeroJitter, 2 * time.Second},
		{"attempt 2 no jitter", 2 * time.Second, 2, zeroJitter, 4 * time.Second},
		{"attempt 3 no jitter", 2 * time.Second, 3, zeroJitter, 8 * time.Second},
		{"attempt 10 capped at 60s", 2 * time.Second, 10, zeroJitter, 60 * time.Second},
		{"attempt 1 -20% jitter", 10 * time.Second, 1, minJitter, 8 * time.Second},
		{"attempt 1 +20% jitter", 10 * time.Second, 1, maxJitter, 12 * time.Second},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeBackoff(tc.initial, tc.attemptNo, tc.jitter); got != tc.want {
				t.Fatalf("ComputeBackoff() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecideRecoveryNext(t *testing.T) {
	snap := mustSnapshotJSON(t, engine.CompiledFlow{
		Retry: engine.CompiledRetry{MaxAttempts: 3, InitialDelayMS: 2000},
	})
	zeroJitter := func() float64 { return 0 }

	status, delay, _ := DecideRecoveryNext(snap, 1, zeroJitter)
	if status != domain.StatusPending || delay != 2*time.Second {
		t.Fatalf("attempt 1/3: got status=%s delay=%v", status, delay)
	}

	status, delay, _ = DecideRecoveryNext(snap, 3, zeroJitter)
	if status != domain.StatusDeadLetter || delay != 0 {
		t.Fatalf("attempt 3/3: got status=%s delay=%v", status, delay)
	}

	status, _, _ = DecideRecoveryNext("{corrupted", 1, zeroJitter)
	if status != domain.StatusDeadLetter {
		t.Fatalf("corrupted snapshot must go straight to dead_letter, got %s", status)
	}
}

func TestExecutionProcessor_ProcessExecution(t *testing.T) {
	baseFlow := engine.CompiledFlow{
		Slug:     "order-to-api",
		Validate: &engine.CompiledValidate{ID: "v", Required: []string{"order_id", "total"}},
		Transform: &engine.CompiledTransform{
			ID: "tr",
			Fields: []engine.CompiledTransformItem{
				{Target: "amount", Path: "$.total", Segments: []string{"total"}},
				{Target: "orderNumber", Path: "$.order_id", Segments: []string{"order_id"}},
			},
		},
		HTTP: engine.CompiledHTTP{
			ID:        "h",
			Method:    "POST",
			URL:       "http://mock-api:8081/orders",
			Origin:    "http://mock-api:8081",
			TimeoutMS: 5000,
		},
		Retry: engine.CompiledRetry{MaxAttempts: 3, InitialDelayMS: 2000},
	}
	snap := mustSnapshotJSON(t, baseFlow)

	t.Run("succeeds preserving JSON number precision", func(t *testing.T) {
		repo := &stubWorkerRepo{}
		status200 := uint16(200)
		disp := &stubDispatcher{res: httpconnector.DispatchResult{Outcome: httpconnector.OutcomeSucceeded, HTTPStatus: &status200}}
		proc := NewExecutionProcessor(repo, disp, 15*time.Second, func() float64 { return 0 })

		claimed := &domain.ClaimedExecution{
			ID:                     10,
			PublicID:               "exec-1",
			FlowSlug:               "order-to-api",
			PayloadJSON:            `{"order_id":"ORD-1","total":9007199254740993}`,
			FlowSnapshot:           snap,
			OutboundIdempotencyKey: "exec-1",
			AttemptNo:              1,
			LeaseToken:             "tok-1",
		}
		res, err := proc.ProcessExecution(context.Background(), claimed, time.Now())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Outcome != domain.StatusSucceeded || repo.finalizeParams.NextStatus != domain.StatusSucceeded {
			t.Fatalf("expected succeeded, got res=%+v finalize=%+v", res, repo.finalizeParams)
		}
		wantBody := `{"amount":9007199254740993,"orderNumber":"ORD-1"}`
		if string(disp.req.Body) != wantBody {
			t.Fatalf("outbound body mismatch: got %s, want %s", string(disp.req.Body), wantBody)
		}
	})

	t.Run("validation failure goes straight to dead_letter without HTTP call", func(t *testing.T) {
		repo := &stubWorkerRepo{}
		disp := &stubDispatcher{}
		proc := NewExecutionProcessor(repo, disp, 15*time.Second, func() float64 { return 0 })

		claimed := &domain.ClaimedExecution{
			ID:           11,
			PublicID:     "exec-2",
			PayloadJSON:  `{"order_id":"ORD-1"}`, // missing total
			FlowSnapshot: snap,
			AttemptNo:    1,
			LeaseToken:   "tok-2",
		}
		res, err := proc.ProcessExecution(context.Background(), claimed, time.Now())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if disp.called {
			t.Fatalf("HTTP dispatcher must not be called when validate fails")
		}
		if res.Outcome != domain.StatusDeadLetter || repo.finalizeParams.ErrorCode != domain.CodeValidationFailed {
			t.Fatalf("expected dead_letter VALIDATION_FAILED, got res=%+v params=%+v", res, repo.finalizeParams)
		}
	})

	t.Run("retryable 503 honors Retry-After and schedules pending retry", func(t *testing.T) {
		repo := &stubWorkerRepo{}
		status503 := uint16(503)
		ra := 12 * time.Second
		disp := &stubDispatcher{res: httpconnector.DispatchResult{
			Outcome:    httpconnector.OutcomeRetryable,
			HTTPStatus: &status503,
			ErrorCode:  domain.CodeTargetStatusRetryable,
			LastError:  "TARGET_STATUS_RETRYABLE: target returned 503",
			RetryAfter: &ra,
		}}
		proc := NewExecutionProcessor(repo, disp, 15*time.Second, func() float64 { return 0 })

		claimed := &domain.ClaimedExecution{
			ID:           12,
			PublicID:     "exec-3",
			PayloadJSON:  `{"order_id":"ORD-1","total":10}`,
			FlowSnapshot: snap,
			AttemptNo:    1,
			LeaseToken:   "tok-3",
		}
		res, err := proc.ProcessExecution(context.Background(), claimed, time.Now())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Outcome != domain.StatusRetryScheduled || repo.finalizeParams.NextStatus != domain.StatusPending || repo.finalizeParams.RetryDelay != 12*time.Second {
			t.Fatalf("expected retry_scheduled with 12s Retry-After, got res=%+v params=%+v", res, repo.finalizeParams)
		}
	})

	t.Run("retryable failure on final attempt moves to dead_letter", func(t *testing.T) {
		repo := &stubWorkerRepo{}
		status500 := uint16(500)
		disp := &stubDispatcher{res: httpconnector.DispatchResult{
			Outcome:    httpconnector.OutcomeRetryable,
			HTTPStatus: &status500,
			ErrorCode:  domain.CodeTargetStatusRetryable,
			LastError:  "TARGET_STATUS_RETRYABLE: target returned 500",
		}}
		proc := NewExecutionProcessor(repo, disp, 15*time.Second, func() float64 { return 0 })

		claimed := &domain.ClaimedExecution{
			ID:           13,
			PublicID:     "exec-4",
			PayloadJSON:  `{"order_id":"ORD-1","total":10}`,
			FlowSnapshot: snap,
			AttemptNo:    3, // MaxAttempts == 3
			LeaseToken:   "tok-4",
		}
		res, err := proc.ProcessExecution(context.Background(), claimed, time.Now())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Outcome != domain.StatusDeadLetter || repo.finalizeParams.NextStatus != domain.StatusDeadLetter {
			t.Fatalf("expected dead_letter on exhausted attempts, got res=%+v params=%+v", res, repo.finalizeParams)
		}
	})

	t.Run("exhausted attempt timeout budget after claim skips HTTP and finalizes TARGET_TIMEOUT", func(t *testing.T) {
		repo := &stubWorkerRepo{}
		disp := &stubDispatcher{}
		proc := NewExecutionProcessor(repo, disp, 100*time.Millisecond, func() float64 { return 0 })

		claimed := &domain.ClaimedExecution{
			ID:           14,
			PublicID:     "exec-5",
			PayloadJSON:  `{"order_id":"ORD-1","total":10}`,
			FlowSnapshot: snap,
			AttemptNo:    1,
			LeaseToken:   "tok-5",
		}
		res, err := proc.ProcessExecution(context.Background(), claimed, time.Now().Add(-200*time.Millisecond))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if disp.called {
			t.Fatalf("HTTP must not be called when attempt budget is already exhausted")
		}
		if res.Outcome != domain.StatusRetryScheduled || repo.finalizeParams.ErrorCode != domain.CodeTargetTimeout {
			t.Fatalf("expected retry_scheduled TARGET_TIMEOUT, got res=%+v params=%+v", res, repo.finalizeParams)
		}
	})

	t.Run("ErrLostLease sets LostLease without error", func(t *testing.T) {
		repo := &stubWorkerRepo{finalizeErr: domain.ErrLostLease}
		status200 := uint16(200)
		disp := &stubDispatcher{res: httpconnector.DispatchResult{Outcome: httpconnector.OutcomeSucceeded, HTTPStatus: &status200}}
		proc := NewExecutionProcessor(repo, disp, 15*time.Second, func() float64 { return 0 })

		claimed := &domain.ClaimedExecution{
			ID:           15,
			PublicID:     "exec-6",
			PayloadJSON:  `{"order_id":"ORD-1","total":10}`,
			FlowSnapshot: snap,
			AttemptNo:    1,
			LeaseToken:   "tok-6",
		}
		res, err := proc.ProcessExecution(context.Background(), claimed, time.Now())
		if err != nil {
			t.Fatalf("expected nil err on ErrLostLease, got %v", err)
		}
		if !res.LostLease {
			t.Fatalf("expected LostLease=true, got %+v", res)
		}
	})
}
