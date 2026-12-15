package controllers

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v2"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/metrics"
	"github.com/lathief/AlurJet/internal/usecases"
)

type webhookIngestDTO struct {
	ExecutionID string `json:"execution_id"`
	Status      string `json:"status"`
}

// WebhookController handles POST /api/v1/webhooks/:slug.
type WebhookController struct {
	uc              *usecases.WebhookUsecase
	logger          *slog.Logger
	metrics         *metrics.Metrics
	maxPayloadBytes int64
}

// NewWebhookController constructs a WebhookController.
func NewWebhookController(uc *usecases.WebhookUsecase, logger *slog.Logger, m *metrics.Metrics, maxPayloadBytes int64) *WebhookController {
	return &WebhookController{
		uc:              uc,
		logger:          logger,
		metrics:         m,
		maxPayloadBytes: maxPayloadBytes,
	}
}

// Ingest handles POST /api/v1/webhooks/:slug following the strict validation order in errors.md:
// 1. Token (middleware) -> 2. Content-Type -> 3. Body size -> 4. X-Event-ID -> 5. JSON -> 6. Flow -> 7. Dedup -> 8. Quota.
func (h *WebhookController) Ingest(c *fiber.Ctx) error {
	if err := validateMediaType(c.Get("Content-Type"), "application/json"); err != nil {
		h.recordIngest("invalid")
		return err
	}

	body := c.Body()
	if h.maxPayloadBytes > 0 && int64(len(body)) > h.maxPayloadBytes {
		h.recordIngest("payload_too_large")
		return domain.NewAppError(http.StatusRequestEntityTooLarge, domain.CodePayloadTooLarge, "payload exceeds maximum allowed size", nil)
	}

	slug := c.Params("slug")
	eventID := c.Get("X-Event-ID")

	res, err := h.uc.IngestWebhook(c.UserContext(), slug, eventID, body)
	if err != nil {
		h.recordIngestError(err)
		return err
	}

	if res.Deduplicated {
		h.recordIngest("deduplicated")
	} else {
		h.recordIngest("accepted")
	}

	if h.logger != nil {
		eventName := "webhook_ingested"
		if res.Deduplicated {
			eventName = "webhook_deduplicated"
		}
		h.logger.Info("webhook accepted",
			"event", eventName,
			"request_id", requestIDFromCtx(c),
			"execution_id", res.ExecutionID,
			"flow_slug", slug,
		)
	}

	return c.Status(http.StatusAccepted).JSON(fiber.Map{
		"data": webhookIngestDTO{
			ExecutionID: res.ExecutionID,
			Status:      res.Status,
		},
	})
}

func (h *WebhookController) recordIngest(result string) {
	if h.metrics != nil {
		h.metrics.IngestTotal.WithLabelValues(result).Inc()
	}
}

func (h *WebhookController) recordIngestError(err error) {
	var appErr *domain.AppError
	if !errors.As(err, &appErr) {
		h.recordIngest("error")
		return
	}
	switch appErr.Code {
	case domain.CodeEventIDConflict:
		h.recordIngest("conflict")
	case domain.CodeFlowCapacityExceeded:
		h.recordIngest("capacity_exceeded")
	case domain.CodeFlowNotFound:
		h.recordIngest("not_found")
	case domain.CodeInvalidEventID, domain.CodeInvalidJSON:
		h.recordIngest("invalid")
	default:
		h.recordIngest("error")
	}
}
