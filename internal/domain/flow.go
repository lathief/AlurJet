package domain

import (
	"context"
	"errors"
	"time"
)

// Attempt error codes exposed in attempt_history, last_error, and logs.
const (
	CodeValidationFailed        = "VALIDATION_FAILED"
	CodeMappingPathNotFound     = "MAPPING_PATH_NOT_FOUND"
	CodeOutboundPayloadTooLarge = "OUTBOUND_PAYLOAD_TOO_LARGE"
	CodeHeaderResolveFailed     = "HEADER_RESOLVE_FAILED"
	CodeOriginNotAllowed        = "ORIGIN_NOT_ALLOWED"
	CodeIPNotAllowed            = "IP_NOT_ALLOWED"
	CodeRedirectRejected        = "REDIRECT_REJECTED"
	CodeTLSError                = "TLS_ERROR"
	CodeTargetStatusRejected    = "TARGET_STATUS_REJECTED"
	CodeTargetStatusRetryable   = "TARGET_STATUS_RETRYABLE"
	CodeTargetTimeout           = "TARGET_TIMEOUT"
	CodeTransportError          = "TRANSPORT_ERROR"
	CodeLeaseExpired            = "LEASE_EXPIRED"
)

// Sentinel errors for flow persistence.
var (
	ErrFlowNotFound     = errors.New("flow not found")
	ErrFlowSlugConflict = errors.New("flow slug already exists")
)

// Flow represents a persisted workflow definition.
type Flow struct {
	ID                     uint64
	Slug                   string
	Name                   string
	DefinitionYAML         string
	CompiledDefinitionJSON string
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

// FlowSummary is the compact list projection returned by GET /api/v1/flows.
type FlowSummary struct {
	ID        uint64
	Slug      string
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// FlowListResult holds a paginated page of flow summaries.
type FlowListResult struct {
	Items []FlowSummary
	Total int64
}

// FlowRepository defines MySQL persistence operations for flows.
type FlowRepository interface {
	Create(ctx context.Context, flow *Flow) error
	GetBySlug(ctx context.Context, slug string) (*Flow, error)
	List(ctx context.Context, page, limit int) (*FlowListResult, error)
	UpdateBySlug(ctx context.Context, flow *Flow) error
}
