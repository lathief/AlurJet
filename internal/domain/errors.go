package domain

import (
	"errors"
	"net/http"
)

// Error codes exposed in HTTP error envelopes and attempt logs.
const (
	CodeInvalidJSON           = "INVALID_JSON"
	CodeInvalidYAML           = "INVALID_YAML"
	CodeInvalidEventID        = "INVALID_EVENT_ID"
	CodeInvalidIdempotencyKey = "INVALID_IDEMPOTENCY_KEY"
	CodeInvalidParameter      = "INVALID_PARAMETER"
	CodeUnauthorized          = "UNAUTHORIZED"
	CodeFlowNotFound          = "FLOW_NOT_FOUND"
	CodeExecutionNotFound     = "EXECUTION_NOT_FOUND"
	CodeFlowSlugConflict      = "FLOW_SLUG_CONFLICT"
	CodeEventIDConflict       = "EVENT_ID_CONFLICT"
	CodeReplayNotAllowed      = "REPLAY_NOT_ALLOWED"
	CodePayloadTooLarge       = "PAYLOAD_TOO_LARGE"
	CodeUnsupportedMediaType  = "UNSUPPORTED_MEDIA_TYPE"
	CodeInvalidFlow           = "INVALID_FLOW"
	CodeFlowCapacityExceeded  = "FLOW_CAPACITY_EXCEEDED"
	CodeInternalError         = "INTERNAL_ERROR"
)

// Sentinel errors for infrastructure and concurrency guards.
var (
	ErrDatabaseUnavailable = errors.New("database unavailable")
	ErrMigrationDirty      = errors.New("database migration state is dirty")
	ErrLostLease           = errors.New("execution lease lost")
)

// AppError represents a structured domain error mapped to an HTTP status and code.
type AppError struct {
	HTTPStatus int
	Code       string
	Message    string
	Err        error
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Message + ": " + e.Err.Error()
	}
	return e.Code + ": " + e.Message
}

func (e *AppError) Unwrap() error {
	return e.Err
}

// NewAppError builds an AppError without leaking internal details to Message.
func NewAppError(status int, code, message string, err error) *AppError {
	return &AppError{
		HTTPStatus: status,
		Code:       code,
		Message:    message,
		Err:        err,
	}
}

// InternalError wraps an unexpected error as HTTP 500 INTERNAL_ERROR.
func InternalError(err error) *AppError {
	return NewAppError(http.StatusInternalServerError, CodeInternalError, "internal server error", err)
}
