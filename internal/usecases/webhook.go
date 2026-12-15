package usecases

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

const (
	minEventIDLen = 1
	maxEventIDLen = 128
)

// WebhookUsecase orchestrates webhook validation, raw-byte hashing, deduplication, and enqueueing.
type WebhookUsecase struct {
	repo             domain.ExecutionRepository
	maxActivePerFlow int
	newUUID          func() (string, error)
}

// NewWebhookUsecase constructs a WebhookUsecase.
func NewWebhookUsecase(repo domain.ExecutionRepository, maxActivePerFlow int) *WebhookUsecase {
	return &WebhookUsecase{
		repo:             repo,
		maxActivePerFlow: maxActivePerFlow,
		newUUID:          domain.NewUUIDv4,
	}
}

// ValidateEventID checks that s is 1-128 printable ASCII characters without spaces (0x21..0x7E).
func ValidateEventID(s string) bool {
	if len(s) < minEventIDLen || len(s) > maxEventIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7E {
			return false
		}
	}
	return true
}

// IngestWebhook validates event ID and JSON body, hashes raw bytes, and persists or deduplicates.
func (u *WebhookUsecase) IngestWebhook(ctx context.Context, slug, eventID string, rawBody []byte) (*domain.IngestWebhookResult, error) {
	if !ValidateEventID(eventID) {
		return nil, domain.NewAppError(
			http.StatusBadRequest,
			domain.CodeInvalidEventID,
			"X-Event-ID must be 1-128 printable ASCII characters without spaces",
			nil,
		)
	}

	if err := engine.ValidateWebhookJSON(rawBody); err != nil {
		return nil, domain.NewAppError(
			http.StatusBadRequest,
			domain.CodeInvalidJSON,
			err.Error(),
			err,
		)
	}

	sum := sha256.Sum256(rawBody)
	payloadHash := hex.EncodeToString(sum[:])

	publicID, err := u.newUUID()
	if err != nil {
		return nil, domain.InternalError(err)
	}

	res, err := u.repo.IngestWebhook(ctx, domain.IngestWebhookParams{
		FlowSlug:         slug,
		EventID:          eventID,
		PublicID:         publicID,
		PayloadJSON:      string(rawBody),
		PayloadHash:      payloadHash,
		MaxActivePerFlow: u.maxActivePerFlow,
	})
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrFlowNotFound):
			return nil, domain.NewAppError(http.StatusNotFound, domain.CodeFlowNotFound, "flow not found", err)
		case errors.Is(err, domain.ErrEventIDConflict):
			return nil, domain.NewAppError(http.StatusConflict, domain.CodeEventIDConflict, "event ID already exists with different payload", err)
		case errors.Is(err, domain.ErrFlowCapacityExceeded):
			return nil, domain.NewAppError(http.StatusTooManyRequests, domain.CodeFlowCapacityExceeded, "flow active execution capacity exceeded", err)
		default:
			return nil, domain.InternalError(err)
		}
	}

	return res, nil
}
