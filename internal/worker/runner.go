package worker

import (
	"context"
	"log/slog"
	"time"
)

// Runner executes background queue polling and graceful shutdown.
// Actual claim, execution engine, and recovery logic are wired in Phase M2.
type Runner struct {
	logger       *slog.Logger
	pollInterval time.Duration
}

// NewRunner constructs a background worker runner.
func NewRunner(logger *slog.Logger, pollInterval time.Duration) *Runner {
	return &Runner{
		logger:       logger,
		pollInterval: pollInterval,
	}
}

// Run blocks until ctx is canceled, polling on pollInterval.
func (r *Runner) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	r.logger.Info("worker started", "event", "worker_started")
	for {
		select {
		case <-ctx.Done():
			r.logger.Info("worker stopping", "event", "worker_stopping")
			return nil
		case <-ticker.C:
			// M2 wires SKIP LOCKED claim, execution, and lease recovery here.
		}
	}
}
