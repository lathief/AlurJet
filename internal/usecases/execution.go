package usecases

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	httpconnector "github.com/lathief/AlurJet/internal/connectors/http"
	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

const (
	maxBackoffDelay       = 60 * time.Second
	defaultInitialBackoff = 2 * time.Second
	backoffJitterFraction = 0.20
	finalizeDBTimeout     = 5 * time.Second
)

// OutboundDispatcher sends transformed webhook payloads to external HTTP targets.
type OutboundDispatcher interface {
	Dispatch(ctx context.Context, req httpconnector.DispatchRequest) httpconnector.DispatchResult
}

// JitterFunc returns a uniform value in [-1.0, +1.0] for +/-20% retry backoff jitter.
type JitterFunc func() float64

// CryptoJitter returns a cryptographically random value in [-1.0, +1.0].
func CryptoJitter() float64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	// Map uint64 uniformly to [-1.0, +1.0].
	u := binary.BigEndian.Uint64(b[:])
	f := float64(u) / float64(math.MaxUint64)
	return (f * 2.0) - 1.0
}

// ComputeBackoff calculates min(initialDelay * 2^(attemptNo-1), 60s) with +/-20% jitter (ADR-009).
func ComputeBackoff(initialDelay time.Duration, attemptNo uint16, jitterFn JitterFunc) time.Duration {
	if initialDelay <= 0 {
		initialDelay = defaultInitialBackoff
	}
	delay := initialDelay
	for i := uint16(1); i < attemptNo; i++ {
		if delay >= maxBackoffDelay/2 {
			delay = maxBackoffDelay
			break
		}
		delay *= 2
	}
	if delay > maxBackoffDelay {
		delay = maxBackoffDelay
	}

	if jitterFn == nil {
		jitterFn = CryptoJitter
	}
	j := jitterFn()
	if j < -1 {
		j = -1
	}
	if j > 1 {
		j = 1
	}

	factor := 1.0 + (backoffJitterFraction * j)
	out := time.Duration(float64(delay) * factor)
	if out < 0 {
		return 0
	}
	return out
}

// DecideRecoveryNext parses an execution's flow_snapshot during lease recovery and decides whether
// to reschedule pending (with jittered backoff) or transition to dead_letter without bumping attempts.
func DecideRecoveryNext(snapshotJSON string, attempts uint16, jitterFn JitterFunc) (string, time.Duration, string) {
	var compiled engine.CompiledFlow
	if err := json.Unmarshal([]byte(snapshotJSON), &compiled); err != nil || compiled.Retry.MaxAttempts <= 0 {
		return domain.StatusDeadLetter, 0, domain.CodeLeaseExpired + ": corrupted flow snapshot during lease recovery"
	}

	if int(attempts) < compiled.Retry.MaxAttempts {
		initial := time.Duration(compiled.Retry.InitialDelayMS) * time.Millisecond
		delay := ComputeBackoff(initial, attempts, jitterFn)
		return domain.StatusPending, delay, domain.CodeLeaseExpired + ": worker lease expired before finalization"
	}
	return domain.StatusDeadLetter, 0, domain.CodeLeaseExpired + ": worker lease expired on final attempt"
}

// ProcessResult reports the committed outcome of a single execution attempt for logging and metrics.
type ProcessResult struct {
	LostLease  bool
	NextStatus string
	Outcome    string // "succeeded", "retry_scheduled", "dead_letter"
	ErrorCode  string
	HTTPStatus *uint16
	Duration   time.Duration
}

// ExecutionProcessor orchestrates running one claimed execution through validate -> transform -> HTTP -> finalize.
type ExecutionProcessor struct {
	repo           domain.WorkerRepository
	outbound       OutboundDispatcher
	attemptTimeout time.Duration
	jitterFn       JitterFunc
	now            func() time.Time
}

// NewExecutionProcessor constructs an ExecutionProcessor.
func NewExecutionProcessor(repo domain.WorkerRepository, outbound OutboundDispatcher, attemptTimeout time.Duration, jitterFn JitterFunc) *ExecutionProcessor {
	if jitterFn == nil {
		jitterFn = CryptoJitter
	}
	return &ExecutionProcessor{
		repo:           repo,
		outbound:       outbound,
		attemptTimeout: attemptTimeout,
		jitterFn:       jitterFn,
		now:            time.Now,
	}
}

// ProcessExecution executes a single claimed attempt within attemptTimeout (measured monotonically from attemptStart)
// and finalizes the state with optimistic lease fencing.
func (p *ExecutionProcessor) ProcessExecution(ctx context.Context, claimed *domain.ClaimedExecution, attemptStart time.Time) (*ProcessResult, error) {
	var compiled engine.CompiledFlow
	if err := json.Unmarshal([]byte(claimed.FlowSnapshot), &compiled); err != nil {
		return p.finalize(ctx, claimed, attemptStart, domain.FinalizeExecutionParams{
			ExecutionID:   claimed.ID,
			AttemptNo:     claimed.AttemptNo,
			LeaseToken:    claimed.LeaseToken,
			NextStatus:    domain.StatusDeadLetter,
			AttemptStatus: domain.AttemptStatusFailed,
			ErrorCode:     domain.CodeValidationFailed,
			LastError:     domain.CodeValidationFailed + ": corrupted flow snapshot",
		})
	}

	// If monotonic attempt budget is already exhausted right after claim commit, skip engine/HTTP (SYSTEM_DESIGN §5.3).
	remaining := p.attemptTimeout - p.now().Sub(attemptStart)
	if remaining <= 0 {
		return p.finalizeRetryable(ctx, claimed, attemptStart, &compiled, domain.CodeTargetTimeout, domain.CodeTargetTimeout+": attempt timeout budget exhausted after claim", nil, nil)
	}

	// Execute optional validate + transform steps on raw snapshot payload.
	outboundBody, err := engine.ExecuteValidateAndTransform(&compiled, []byte(claimed.PayloadJSON))
	if err != nil {
		errCode := domain.CodeValidationFailed
		lastErr := domain.CodeValidationFailed + ": step execution failed"
		var stepErr *engine.StepError
		if errors.As(err, &stepErr) {
			errCode = stepErr.Code
			lastErr = stepErr.Error()
		}
		return p.finalize(ctx, claimed, attemptStart, domain.FinalizeExecutionParams{
			ExecutionID:   claimed.ID,
			AttemptNo:     claimed.AttemptNo,
			LeaseToken:    claimed.LeaseToken,
			NextStatus:    domain.StatusDeadLetter,
			AttemptStatus: domain.AttemptStatusFailed,
			ErrorCode:     errCode,
			LastError:     truncateErr(lastErr),
		})
	}

	// Re-check monotonic remaining budget and bound HTTP call by min(stepTimeout, remaining).
	remaining = p.attemptTimeout - p.now().Sub(attemptStart)
	if remaining <= 0 {
		return p.finalizeRetryable(ctx, claimed, attemptStart, &compiled, domain.CodeTargetTimeout, domain.CodeTargetTimeout+": attempt timeout budget exhausted before dispatch", nil, nil)
	}
	stepTimeout := time.Duration(compiled.HTTP.TimeoutMS) * time.Millisecond
	httpTimeout := remaining
	if stepTimeout > 0 && stepTimeout < httpTimeout {
		httpTimeout = stepTimeout
	}

	httpCtx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	dispatchRes := p.outbound.Dispatch(httpCtx, httpconnector.DispatchRequest{
		HTTP:           compiled.HTTP,
		Body:           outboundBody,
		IdempotencyKey: claimed.OutboundIdempotencyKey,
	})

	switch dispatchRes.Outcome {
	case httpconnector.OutcomeSucceeded:
		return p.finalize(ctx, claimed, attemptStart, domain.FinalizeExecutionParams{
			ExecutionID:   claimed.ID,
			AttemptNo:     claimed.AttemptNo,
			LeaseToken:    claimed.LeaseToken,
			NextStatus:    domain.StatusSucceeded,
			AttemptStatus: domain.AttemptStatusSucceeded,
			HTTPStatus:    dispatchRes.HTTPStatus,
		})

	case httpconnector.OutcomeRetryable:
		return p.finalizeRetryable(ctx, claimed, attemptStart, &compiled, dispatchRes.ErrorCode, dispatchRes.LastError, dispatchRes.HTTPStatus, dispatchRes.RetryAfter)

	default:
		return p.finalize(ctx, claimed, attemptStart, domain.FinalizeExecutionParams{
			ExecutionID:   claimed.ID,
			AttemptNo:     claimed.AttemptNo,
			LeaseToken:    claimed.LeaseToken,
			NextStatus:    domain.StatusDeadLetter,
			AttemptStatus: domain.AttemptStatusFailed,
			HTTPStatus:    dispatchRes.HTTPStatus,
			ErrorCode:     dispatchRes.ErrorCode,
			LastError:     truncateErr(dispatchRes.LastError),
		})
	}
}

func (p *ExecutionProcessor) finalizeRetryable(
	ctx context.Context,
	claimed *domain.ClaimedExecution,
	attemptStart time.Time,
	compiled *engine.CompiledFlow,
	errorCode, lastError string,
	httpStatus *uint16,
	retryAfter *time.Duration,
) (*ProcessResult, error) {
	nextStatus := domain.StatusDeadLetter
	var retryDelay time.Duration

	if int(claimed.AttemptNo) < compiled.Retry.MaxAttempts {
		nextStatus = domain.StatusPending
		if retryAfter != nil {
			retryDelay = *retryAfter
		} else {
			initial := time.Duration(compiled.Retry.InitialDelayMS) * time.Millisecond
			retryDelay = ComputeBackoff(initial, claimed.AttemptNo, p.jitterFn)
		}
	}

	return p.finalize(ctx, claimed, attemptStart, domain.FinalizeExecutionParams{
		ExecutionID:   claimed.ID,
		AttemptNo:     claimed.AttemptNo,
		LeaseToken:    claimed.LeaseToken,
		NextStatus:    nextStatus,
		AttemptStatus: domain.AttemptStatusFailed,
		HTTPStatus:    httpStatus,
		ErrorCode:     errorCode,
		LastError:     truncateErr(lastError),
		RetryDelay:    retryDelay,
	})
}

func (p *ExecutionProcessor) finalize(
	ctx context.Context,
	claimed *domain.ClaimedExecution,
	attemptStart time.Time,
	params domain.FinalizeExecutionParams,
) (*ProcessResult, error) {
	// Detach parent cancellation so an in-flight finalization still has a bounded 5s DB commit budget during graceful shutdown.
	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finalizeDBTimeout)
	defer cancel()

	if err := p.repo.Finalize(finCtx, params); err != nil {
		if errors.Is(err, domain.ErrLostLease) {
			return &ProcessResult{
				LostLease: true,
				Duration:  p.now().Sub(attemptStart),
			}, nil
		}
		return nil, fmt.Errorf("finalize execution %s attempt %d: %w", claimed.PublicID, claimed.AttemptNo, err)
	}

	outcome := params.NextStatus
	if params.NextStatus == domain.StatusPending {
		outcome = domain.StatusRetryScheduled
	}
	return &ProcessResult{
		NextStatus: params.NextStatus,
		Outcome:    outcome,
		ErrorCode:  params.ErrorCode,
		HTTPStatus: params.HTTPStatus,
		Duration:   p.now().Sub(attemptStart),
	}, nil
}

func truncateErr(s string) string {
	if len(s) <= 255 {
		return s
	}
	return s[:255]
}
