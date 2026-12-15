package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/metrics"
	"github.com/lathief/AlurJet/internal/usecases"
)

const (
	defaultStatsInterval = 10 * time.Second
	claimDBTimeout       = 5 * time.Second
	recoveryDBTimeout    = 10 * time.Second
	statsDBTimeout       = 3 * time.Second
)

// Options configures the background worker pool, lease recovery, and queue metrics loops.
type Options struct {
	Logger           *slog.Logger
	Repo             domain.WorkerRepository
	Processor        *usecases.ExecutionProcessor
	Metrics          *metrics.Metrics
	PollInterval     time.Duration
	LeaseDuration    time.Duration
	Concurrency      int
	RecoveryInterval time.Duration
	RecoveryBatch    int
	StatsInterval    time.Duration
	JitterFn         usecases.JitterFunc
}

// Runner executes concurrent queue polling, adaptive claim loops, lease recovery, and queue metrics updates.
type Runner struct {
	logger           *slog.Logger
	repo             domain.WorkerRepository
	processor        *usecases.ExecutionProcessor
	metrics          *metrics.Metrics
	pollInterval     time.Duration
	leaseDuration    time.Duration
	concurrency      int
	recoveryInterval time.Duration
	recoveryBatch    int
	statsInterval    time.Duration
	jitterFn         usecases.JitterFunc
}

// NewRunner constructs a background worker Runner.
func NewRunner(opts Options) *Runner {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 1
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 2 * time.Second
	}
	if opts.LeaseDuration <= 0 {
		opts.LeaseDuration = 60 * time.Second
	}
	if opts.RecoveryInterval <= 0 {
		opts.RecoveryInterval = 15 * time.Second
	}
	if opts.RecoveryBatch <= 0 {
		opts.RecoveryBatch = 50
	}
	if opts.StatsInterval <= 0 {
		opts.StatsInterval = defaultStatsInterval
	}
	if opts.JitterFn == nil {
		opts.JitterFn = usecases.CryptoJitter
	}
	return &Runner{
		logger:           opts.Logger,
		repo:             opts.Repo,
		processor:        opts.Processor,
		metrics:          opts.Metrics,
		pollInterval:     opts.PollInterval,
		leaseDuration:    opts.LeaseDuration,
		concurrency:      opts.Concurrency,
		recoveryInterval: opts.RecoveryInterval,
		recoveryBatch:    opts.RecoveryBatch,
		statsInterval:    opts.StatsInterval,
		jitterFn:         opts.JitterFn,
	}
}

// Run starts lease recovery, metrics refresh, and concurrency worker slots, blocking until ctx is canceled
// and all active in-flight attempts finish cleanly.
func (r *Runner) Run(ctx context.Context) error {
	r.logger.Info("worker started",
		"event", "worker_started",
		"concurrency", r.concurrency,
	)

	// Minimum lease recovery runs immediately at startup before polling (SYSTEM_DESIGN §5.6).
	if _, err := r.RunRecoveryOnce(ctx); err != nil && ctx.Err() == nil {
		r.logger.Error("startup lease recovery failed", "event", "lease_recovery_error", "error", err.Error())
	}
	r.RefreshQueueMetrics(ctx)

	var wg sync.WaitGroup

	// Periodic lease recovery loop (runs regardless of whether new claims occur).
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.recoveryLoop(ctx)
	}()

	// Periodic queue depth & oldest ready age metrics loop.
	if r.metrics != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.statsLoop(ctx)
		}()
	}

	// Concurrent claim/execute worker slots.
	for i := 0; i < r.concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.workerLoop(ctx)
		}()
	}

	<-ctx.Done()
	r.logger.Info("worker stopping", "event", "worker_stopping")
	wg.Wait()
	return nil
}

func (r *Runner) workerLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}

		worked, err := r.ClaimAndProcessOne(ctx)
		if err != nil && ctx.Err() == nil {
			r.logger.Error("worker claim or process failed",
				"event", "worker_attempt_error",
				"error", err.Error(),
			)
		}

		// Adaptive polling: if a job was claimed and processed, immediately poll again without waiting.
		if worked {
			continue
		}

		timer := time.NewTimer(r.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (r *Runner) recoveryLoop(ctx context.Context) {
	ticker := time.NewTicker(r.recoveryInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := r.RunRecoveryOnce(ctx); err != nil && ctx.Err() == nil {
				r.logger.Error("periodic lease recovery failed",
					"event", "lease_recovery_error",
					"error", err.Error(),
				)
			}
		}
	}
}

func (r *Runner) statsLoop(ctx context.Context) {
	ticker := time.NewTicker(r.statsInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.RefreshQueueMetrics(ctx)
		}
	}
}

// ClaimAndProcessOne claims one ready execution (if any) and processes it end-to-end.
// Returns true if an execution was claimed.
func (r *Runner) ClaimAndProcessOne(ctx context.Context) (bool, error) {
	leaseToken, err := domain.NewUUIDv4()
	if err != nil {
		return false, err
	}

	// Start monotonic attempt timer BEFORE querying MySQL on claim (SYSTEM_DESIGN §5.3).
	attemptStart := time.Now()

	claimCtx, cancel := context.WithTimeout(ctx, claimDBTimeout)
	claimed, err := r.repo.ClaimNext(claimCtx, leaseToken, r.leaseDuration)
	cancel()
	if err != nil {
		return false, err
	}
	if claimed == nil {
		return false, nil
	}

	res, err := r.processor.ProcessExecution(ctx, claimed, attemptStart)
	if err != nil {
		return true, err
	}

	// Do not record transition logs or outcome metrics if lease fencing rejected finalization (§5.5).
	if res.LostLease {
		r.logger.Warn("execution lease lost before finalization",
			"event", "execution_lease_lost",
			"execution_id", claimed.PublicID,
			"flow_slug", claimed.FlowSlug,
			"attempt", claimed.AttemptNo,
			"duration_ms", res.Duration.Milliseconds(),
		)
		return true, nil
	}

	if r.metrics != nil {
		r.metrics.AttemptsTotal.WithLabelValues(res.Outcome).Inc()
		r.metrics.AttemptDurationSeconds.Observe(res.Duration.Seconds())
	}

	// Log transition only AFTER commit succeeded (§5.7). Never log payload, headers, or tokens.
	r.logger.Info("execution attempt finalized",
		"event", "execution_attempt_finalized",
		"execution_id", claimed.PublicID,
		"flow_slug", claimed.FlowSlug,
		"attempt", claimed.AttemptNo,
		"outcome", res.Outcome,
		"duration_ms", res.Duration.Milliseconds(),
		"error_code", res.ErrorCode,
	)
	return true, nil
}

// RunRecoveryOnce executes one bounded batch of expired lease recovery.
func (r *Runner) RunRecoveryOnce(ctx context.Context) ([]domain.RecoveredExecution, error) {
	recCtx, cancel := context.WithTimeout(ctx, recoveryDBTimeout)
	defer cancel()

	recovered, err := r.repo.RecoverExpired(recCtx, r.recoveryBatch, func(snapshotJSON string, attempts uint16) (string, time.Duration, string) {
		return usecases.DecideRecoveryNext(snapshotJSON, attempts, r.jitterFn)
	})
	if err != nil {
		return nil, err
	}
	if len(recovered) == 0 {
		return nil, nil
	}

	if r.metrics != nil {
		r.metrics.LeaseRecoveriesTotal.Add(float64(len(recovered)))
	}
	for _, rec := range recovered {
		r.logger.Warn("expired execution lease recovered",
			"event", "execution_lease_recovered",
			"execution_id", rec.PublicID,
			"flow_slug", rec.FlowSlug,
			"attempt", rec.AttemptNo,
			"next_status", rec.NextStatus,
			"error_code", domain.CodeLeaseExpired,
		)
	}
	return recovered, nil
}

// RefreshQueueMetrics updates Prometheus execution status gauges and oldest ready age.
func (r *Runner) RefreshQueueMetrics(ctx context.Context) {
	if r.metrics == nil {
		return
	}
	statsCtx, cancel := context.WithTimeout(ctx, statsDBTimeout)
	defer cancel()

	stats, err := r.repo.GetQueueStats(statsCtx)
	if err != nil {
		if ctx.Err() == nil {
			r.logger.Error("refresh queue metrics failed", "event", "metrics_refresh_error", "error", err.Error())
		}
		return
	}

	r.metrics.Executions.WithLabelValues(domain.StatusPending).Set(float64(stats.Pending))
	r.metrics.Executions.WithLabelValues(domain.StatusRetryScheduled).Set(float64(stats.RetryScheduled))
	r.metrics.Executions.WithLabelValues(domain.StatusRunning).Set(float64(stats.Running))
	r.metrics.Executions.WithLabelValues(domain.StatusSucceeded).Set(float64(stats.Succeeded))
	r.metrics.Executions.WithLabelValues(domain.StatusDeadLetter).Set(float64(stats.DeadLetter))
	r.metrics.OldestReadyAgeSeconds.Set(stats.OldestReadyAgeSeconds)
}
