package worker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	httpconnector "github.com/lathief/AlurJet/internal/connectors/http"
	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
	"github.com/lathief/AlurJet/internal/metrics"
	"github.com/lathief/AlurJet/internal/usecases"
)

type fakeWorkerRepo struct {
	mu             sync.Mutex
	queue          []*domain.ClaimedExecution
	finalized      []domain.FinalizeExecutionParams
	recovered      []domain.RecoveredExecution
	recoverCalls   int
	statsCalls     int
	retentionCalls int
	retentionBatch []int64
	claimDoneCh    chan struct{}
}

func (f *fakeWorkerRepo) ClaimNext(_ context.Context, leaseToken string, _ time.Duration) (*domain.ClaimedExecution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return nil, nil
	}
	item := f.queue[0]
	f.queue = f.queue[1:]
	item.LeaseToken = leaseToken
	return item, nil
}

func (f *fakeWorkerRepo) Finalize(_ context.Context, params domain.FinalizeExecutionParams) error {
	f.mu.Lock()
	f.finalized = append(f.finalized, params)
	ch := f.claimDoneCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}

func (f *fakeWorkerRepo) RecoverExpired(_ context.Context, _ int, _ domain.RecoveryDecisionFunc) ([]domain.RecoveredExecution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recoverCalls++
	out := f.recovered
	f.recovered = nil
	return out, nil
}

func (f *fakeWorkerRepo) GetQueueStats(_ context.Context) (*domain.QueueStats, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statsCalls++
	return &domain.QueueStats{Pending: 1, RetryScheduled: 2, Running: 0, Succeeded: 3, DeadLetter: 1, OldestReadyAgeSeconds: 4.5}, nil
}

func (f *fakeWorkerRepo) DeleteExpiredTerminal(_ context.Context, _, _ int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retentionCalls++
	if len(f.retentionBatch) == 0 {
		return 0, nil
	}
	n := f.retentionBatch[0]
	f.retentionBatch = f.retentionBatch[1:]
	return n, nil
}

type fakeDispatcher struct{}

func (fakeDispatcher) Dispatch(_ context.Context, _ httpconnector.DispatchRequest) httpconnector.DispatchResult {
	s := uint16(200)
	return httpconnector.DispatchResult{Outcome: httpconnector.OutcomeSucceeded, HTTPStatus: &s}
}

func TestRunner_AdaptivePollingStartupRecoveryAndGracefulShutdown(t *testing.T) {
	snapBytes, _ := json.Marshal(engine.CompiledFlow{
		Slug:  "order-to-api",
		HTTP:  engine.CompiledHTTP{ID: "h", Method: "POST", URL: "http://mock-api:8081/orders", TimeoutMS: 5000},
		Retry: engine.CompiledRetry{MaxAttempts: 3, InitialDelayMS: 2000},
	})

	doneCh := make(chan struct{}, 2)
	repo := &fakeWorkerRepo{
		queue: []*domain.ClaimedExecution{
			{ID: 1, PublicID: "exec-1", FlowSlug: "order-to-api", PayloadJSON: `{"a":1}`, FlowSnapshot: string(snapBytes), OutboundIdempotencyKey: "exec-1", AttemptNo: 1},
			{ID: 2, PublicID: "exec-2", FlowSlug: "order-to-api", PayloadJSON: `{"a":2}`, FlowSnapshot: string(snapBytes), OutboundIdempotencyKey: "exec-2", AttemptNo: 1},
		},
		recovered: []domain.RecoveredExecution{
			{ExecutionID: 99, PublicID: "exec-99", FlowSlug: "order-to-api", AttemptNo: 1, NextStatus: domain.StatusPending},
		},
		claimDoneCh: doneCh,
	}

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	m := metrics.New()
	proc := usecases.NewExecutionProcessor(repo, fakeDispatcher{}, 15*time.Second, func() float64 { return 0 })

	runner := NewRunner(Options{
		Logger:           logger,
		Repo:             repo,
		Processor:        proc,
		Metrics:          m,
		PollInterval:     5 * time.Second, // Long poll interval proves adaptive polling processes item 2 immediately!
		LeaseDuration:    60 * time.Second,
		Concurrency:      1,
		RecoveryInterval: 5 * time.Second,
		RecoveryBatch:    50,
		StatsInterval:    5 * time.Second,
	})

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- runner.Run(ctx)
	}()

	// Both queued executions should complete almost immediately (< 500ms) despite 5s PollInterval.
	for i := 0; i < 2; i++ {
		select {
		case <-doneCh:
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("timed out waiting for adaptive polling to process execution %d", i+1)
		}
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("runner.Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("runner did not shut down cleanly")
	}

	repo.mu.Lock()
	defer repo.mu.Unlock()
	if len(repo.finalized) != 2 {
		t.Fatalf("expected 2 finalized executions, got %d", len(repo.finalized))
	}
	if repo.recoverCalls < 1 {
		t.Fatalf("expected startup lease recovery to run at least once")
	}
	if repo.statsCalls < 1 {
		t.Fatalf("expected startup metrics refresh to run at least once")
	}
}

func TestRunner_RunRetentionOnce(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	t.Run("disabled when RetentionDays is 0", func(t *testing.T) {
		repo := &fakeWorkerRepo{retentionBatch: []int64{10}}
		r := NewRunner(Options{
			Logger:        logger,
			Repo:          repo,
			RetentionDays: 0,
		})
		deleted, err := r.RunRetentionOnce(context.Background())
		if err != nil || deleted != 0 || repo.retentionCalls != 0 {
			t.Fatalf("expected no-op when disabled, got deleted=%d calls=%d err=%v", deleted, repo.retentionCalls, err)
		}
	})

	t.Run("drains batches until partial batch returned", func(t *testing.T) {
		repo := &fakeWorkerRepo{retentionBatch: []int64{5, 5, 2}}
		r := NewRunner(Options{
			Logger:         logger,
			Repo:           repo,
			RetentionDays:  14,
			RetentionBatch: 5,
		})
		deleted, err := r.RunRetentionOnce(context.Background())
		if err != nil {
			t.Fatalf("RunRetentionOnce error: %v", err)
		}
		if deleted != 12 || repo.retentionCalls != 3 {
			t.Fatalf("expected deleted=12 across 3 batches, got deleted=%d calls=%d", deleted, repo.retentionCalls)
		}
	})
}
