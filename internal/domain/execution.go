package domain

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"
)

// Stored execution statuses in MySQL (ADR-007) and derived API/metric status.
const (
	StatusPending        = "pending"
	StatusRunning        = "running"
	StatusSucceeded      = "succeeded"
	StatusDeadLetter     = "dead_letter"
	StatusRetryScheduled = "retry_scheduled" // Derived: status == pending && attempts > 0
)

// Stored execution_attempts statuses in MySQL.
const (
	AttemptStatusRunning      = "running"
	AttemptStatusSucceeded    = "succeeded"
	AttemptStatusFailed       = "failed"
	AttemptStatusLeaseExpired = "lease_expired"
)

// Sentinel errors for execution persistence, webhook ingestion, and replay.
var (
	ErrExecutionNotFound    = errors.New("execution not found")
	ErrEventIDConflict      = errors.New("event id conflict with different payload")
	ErrFlowCapacityExceeded = errors.New("flow active execution capacity exceeded")
	ErrReplayNotAllowed     = errors.New("execution replay not allowed")
)

// IsValidExecutionStatusFilter reports whether status is one of the 5 API execution statuses.
func IsValidExecutionStatusFilter(status string) bool {
	switch status {
	case StatusPending, StatusRunning, StatusRetryScheduled, StatusSucceeded, StatusDeadLetter:
		return true
	default:
		return false
	}
}

// IsValidUUID reports whether s is a valid 36-character canonical RFC 4122 UUID string.
func IsValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// DeriveExecutionStatus maps stored (status, attempts) to the external API/metric status (ADR-007).
func DeriveExecutionStatus(storedStatus string, attempts uint16) string {
	if storedStatus == StatusPending && attempts > 0 {
		return StatusRetryScheduled
	}
	return storedStatus
}

// NewUUIDv4 generates a lowercase RFC 4122 version-4 UUID using crypto/rand.
func NewUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// IngestWebhookParams holds validated inputs for persisting or deduplicating a webhook execution.
type IngestWebhookParams struct {
	FlowSlug         string
	EventID          string
	PublicID         string
	PayloadJSON      string
	PayloadHash      string
	MaxActivePerFlow int
}

// IngestWebhookResult is returned after webhook ingestion commits or deduplicates.
type IngestWebhookResult struct {
	ExecutionID  string
	Status       string
	Deduplicated bool
}

// ClaimedExecution carries all data needed by the worker to run one attempt after claim commits.
type ClaimedExecution struct {
	ID                     uint64
	PublicID               string
	FlowID                 uint64
	FlowSlug               string
	PayloadJSON            string
	FlowSnapshot           string
	OutboundIdempotencyKey string
	AttemptNo              uint16
	LeaseToken             string
	ClaimedAtDB            time.Time
	LeaseUntilDB           time.Time
}

// FinalizeExecutionParams describes the outcome of a single worker attempt.
type FinalizeExecutionParams struct {
	ExecutionID   uint64
	AttemptNo     uint16
	LeaseToken    string
	NextStatus    string // StatusSucceeded, StatusPending (retry), or StatusDeadLetter
	AttemptStatus string // AttemptStatusSucceeded or AttemptStatusFailed
	HTTPStatus    *uint16
	ErrorCode     string
	LastError     string
	RetryDelay    time.Duration // Used only when NextStatus == StatusPending
}

// RecoveredExecution summarizes a single expired lease recovered by the worker.
type RecoveredExecution struct {
	ExecutionID uint64
	PublicID    string
	FlowSlug    string
	AttemptNo   uint16
	NextStatus  string // StatusPending or StatusDeadLetter
}

// QueueStats holds aggregate queue counts and oldest ready execution age for Prometheus metrics.
type QueueStats struct {
	Pending               int64
	RetryScheduled        int64
	Running               int64
	Succeeded             int64
	DeadLetter            int64
	OldestReadyAgeSeconds float64
}

// RecoveryDecisionFunc determines the post-recovery state and retry delay from an execution snapshot.
type RecoveryDecisionFunc func(snapshotJSON string, attempts uint16) (nextStatus string, retryDelay time.Duration, lastError string)

// ExecutionListFilter defines query filters and pagination for listing executions.
type ExecutionListFilter struct {
	FlowSlug string
	Status   string
	EventID  string
	Page     int
	Limit    int
}

// ExecutionSummary represents a compact execution entry returned by GET /api/v1/executions.
type ExecutionSummary struct {
	ExecutionID string
	FlowSlug    string
	Status      string
	Attempts    uint16
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ExecutionListResult holds a paginated list of executions and total count.
type ExecutionListResult struct {
	Items []ExecutionSummary
	Total int64
}

// AttemptHistoryItem represents one attempt record in GET /api/v1/executions/{id}.
type AttemptHistoryItem struct {
	Attempt    uint16
	Status     string
	HTTPStatus *uint16
	ErrorCode  *string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// ExecutionDetail represents full non-sensitive execution state and attempt history.
type ExecutionDetail struct {
	ExecutionID    string
	FlowSlug       string
	Status         string
	Attempts       uint16
	LastError      *string
	ReplayedFromID *string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	AttemptHistory []AttemptHistoryItem
}

// ReplayExecutionParams holds validated inputs for replaying a dead_letter execution.
type ReplayExecutionParams struct {
	SourcePublicID   string
	NewPublicID      string
	IdempotencyKey   string
	UseCurrentFlow   bool
	MaxActivePerFlow int
}

// ReplayExecutionResult is returned after a replay commits or deduplicates.
type ReplayExecutionResult struct {
	ExecutionID    string
	ReplayedFromID string
	FlowSlug       string
	Status         string
	Deduplicated   bool
}

// ExecutionRepository defines MySQL persistence operations for webhook ingestion.
type ExecutionRepository interface {
	IngestWebhook(ctx context.Context, params IngestWebhookParams) (*IngestWebhookResult, error)
}

// ExecutionManagementRepository defines query and replay operations for management API endpoints.
type ExecutionManagementRepository interface {
	ListExecutions(ctx context.Context, filter ExecutionListFilter) (*ExecutionListResult, error)
	GetExecutionDetail(ctx context.Context, publicID string) (*ExecutionDetail, error)
	ReplayExecution(ctx context.Context, params ReplayExecutionParams) (*ReplayExecutionResult, error)
}

// WorkerRepository defines MySQL queue claim, fencing finalization, lease recovery, retention, and metrics operations.
type WorkerRepository interface {
	ClaimNext(ctx context.Context, leaseToken string, leaseDuration time.Duration) (*ClaimedExecution, error)
	Finalize(ctx context.Context, params FinalizeExecutionParams) error
	RecoverExpired(ctx context.Context, batchSize int, decide RecoveryDecisionFunc) ([]RecoveredExecution, error)
	GetQueueStats(ctx context.Context) (*QueueStats, error)
	DeleteExpiredTerminal(ctx context.Context, retentionDays, batchSize int) (int64, error)
}
