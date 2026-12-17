package controllers

import (
	"log/slog"
	"net/http"

	"github.com/gofiber/fiber/v2"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/usecases"
)

type executionSummaryDTO struct {
	ExecutionID string `json:"execution_id"`
	FlowSlug    string `json:"flow_slug"`
	Status      string `json:"status"`
	Attempts    uint16 `json:"attempts"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

type attemptHistoryDTO struct {
	Attempt    uint16  `json:"attempt"`
	Status     string  `json:"status"`
	HTTPStatus *uint16 `json:"http_status"`
	ErrorCode  *string `json:"error_code"`
	StartedAt  string  `json:"started_at"`
	FinishedAt *string `json:"finished_at"`
}

type executionDetailDTO struct {
	ExecutionID    string              `json:"execution_id"`
	FlowSlug       string              `json:"flow_slug"`
	Status         string              `json:"status"`
	Attempts       uint16              `json:"attempts"`
	LastError      *string             `json:"last_error"`
	ReplayedFromID *string             `json:"replayed_from_id"`
	CreatedAt      string              `json:"created_at"`
	UpdatedAt      string              `json:"updated_at"`
	AttemptHistory []attemptHistoryDTO `json:"attempt_history"`
}

type executionReplayDTO struct {
	ExecutionID    string `json:"execution_id"`
	ReplayedFromID string `json:"replayed_from_id"`
	Status         string `json:"status"`
}

// ExecutionController handles /api/v1/executions endpoints.
type ExecutionController struct {
	uc     *usecases.ExecutionUsecase
	logger *slog.Logger
}

// NewExecutionController constructs an ExecutionController.
func NewExecutionController(uc *usecases.ExecutionUsecase, logger *slog.Logger) *ExecutionController {
	return &ExecutionController{
		uc:     uc,
		logger: logger,
	}
}

// List handles GET /api/v1/executions.
func (h *ExecutionController) List(c *fiber.Ctx) error {
	page, limit, err := parsePagination(c)
	if err != nil {
		return err
	}

	res, err := h.uc.ListExecutions(c.UserContext(), domain.ExecutionListFilter{
		FlowSlug: c.Query("flow"),
		Status:   c.Query("status"),
		EventID:  c.Query("event_id"),
		Page:     page,
		Limit:    limit,
	})
	if err != nil {
		return err
	}

	items := make([]executionSummaryDTO, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, executionSummaryDTO{
			ExecutionID: it.ExecutionID,
			FlowSlug:    it.FlowSlug,
			Status:      it.Status,
			Attempts:    it.Attempts,
			CreatedAt:   formatTimeUTC(it.CreatedAt),
			UpdatedAt:   formatTimeUTC(it.UpdatedAt),
		})
	}

	return c.Status(http.StatusOK).JSON(fiber.Map{
		"data": items,
		"meta": paginationMeta{
			Page:  page,
			Limit: limit,
			Total: res.Total,
		},
	})
}

// GetByID handles GET /api/v1/executions/:id.
func (h *ExecutionController) GetByID(c *fiber.Ctx) error {
	detail, err := h.uc.GetExecution(c.UserContext(), c.Params("id"))
	if err != nil {
		return err
	}

	history := make([]attemptHistoryDTO, 0, len(detail.AttemptHistory))
	for _, att := range detail.AttemptHistory {
		var finishedAt *string
		if att.FinishedAt != nil {
			v := formatTimeUTC(*att.FinishedAt)
			finishedAt = &v
		}
		history = append(history, attemptHistoryDTO{
			Attempt:    att.Attempt,
			Status:     att.Status,
			HTTPStatus: att.HTTPStatus,
			ErrorCode:  att.ErrorCode,
			StartedAt:  formatTimeUTC(att.StartedAt),
			FinishedAt: finishedAt,
		})
	}

	return c.Status(http.StatusOK).JSON(fiber.Map{
		"data": executionDetailDTO{
			ExecutionID:    detail.ExecutionID,
			FlowSlug:       detail.FlowSlug,
			Status:         detail.Status,
			Attempts:       detail.Attempts,
			LastError:      detail.LastError,
			ReplayedFromID: detail.ReplayedFromID,
			CreatedAt:      formatTimeUTC(detail.CreatedAt),
			UpdatedAt:      formatTimeUTC(detail.UpdatedAt),
			AttemptHistory: history,
		},
	})
}

// Replay handles POST /api/v1/executions/:id/replay.
func (h *ExecutionController) Replay(c *fiber.Ctx) error {
	useCurrentFlow, err := parseUseCurrentFlow(c.Query("use_current_flow"))
	if err != nil {
		return err
	}

	res, err := h.uc.ReplayExecution(
		c.UserContext(),
		c.Params("id"),
		c.Get("Idempotency-Key"),
		useCurrentFlow,
	)
	if err != nil {
		return err
	}

	if h.logger != nil {
		eventName := "execution_replayed"
		if res.Deduplicated {
			eventName = "execution_replay_deduplicated"
		}
		h.logger.Info("execution replay accepted",
			"event", eventName,
			"request_id", requestIDFromCtx(c),
			"execution_id", res.ExecutionID,
			"replayed_from_id", res.ReplayedFromID,
			"flow_slug", res.FlowSlug,
		)
	}

	return c.Status(http.StatusAccepted).JSON(fiber.Map{
		"data": executionReplayDTO{
			ExecutionID:    res.ExecutionID,
			ReplayedFromID: res.ReplayedFromID,
			Status:         res.Status,
		},
	})
}

func parseUseCurrentFlow(raw string) (bool, error) {
	switch raw {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "use_current_flow must be true or false", nil)
	}
}
