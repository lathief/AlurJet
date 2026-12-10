package controllers

import (
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/usecases"
)

const (
	rfc3339MillisUTC = "2006-01-02T15:04:05.000Z"
	defaultPage      = 1
	defaultLimit     = 20
)

type flowSummaryDTO struct {
	ID        uint64 `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type flowDetailDTO struct {
	ID             uint64 `json:"id"`
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	DefinitionYAML string `json:"definition_yaml"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

type paginationMeta struct {
	Page  int   `json:"page"`
	Limit int   `json:"limit"`
	Total int64 `json:"total"`
}

// FlowController handles /api/v1/flows endpoints.
type FlowController struct {
	uc               *usecases.FlowUsecase
	maxFlowYAMLBytes int64
}

// NewFlowController constructs a FlowController.
func NewFlowController(uc *usecases.FlowUsecase, maxFlowYAMLBytes int64) *FlowController {
	return &FlowController{
		uc:               uc,
		maxFlowYAMLBytes: maxFlowYAMLBytes,
	}
}

// Create handles POST /api/v1/flows.
func (h *FlowController) Create(c *fiber.Ctx) error {
	if err := validateMediaType(c.Get("Content-Type"), "application/yaml"); err != nil {
		return err
	}
	body := c.Body()
	if h.maxFlowYAMLBytes > 0 && int64(len(body)) > h.maxFlowYAMLBytes {
		return domain.NewAppError(http.StatusRequestEntityTooLarge, domain.CodePayloadTooLarge, "flow YAML exceeds maximum allowed size", nil)
	}

	flow, err := h.uc.CreateFlow(c.UserContext(), body)
	if err != nil {
		return err
	}

	return c.Status(http.StatusCreated).JSON(fiber.Map{
		"data": toFlowSummaryDTO(flow),
	})
}

// List handles GET /api/v1/flows.
func (h *FlowController) List(c *fiber.Ctx) error {
	page, limit, err := parsePagination(c)
	if err != nil {
		return err
	}

	res, err := h.uc.ListFlows(c.UserContext(), page, limit)
	if err != nil {
		return err
	}

	items := make([]flowSummaryDTO, 0, len(res.Items))
	for _, s := range res.Items {
		items = append(items, flowSummaryDTO{
			ID:        s.ID,
			Slug:      s.Slug,
			Name:      s.Name,
			CreatedAt: formatTimeUTC(s.CreatedAt),
			UpdatedAt: formatTimeUTC(s.UpdatedAt),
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

// GetBySlug handles GET /api/v1/flows/:slug.
func (h *FlowController) GetBySlug(c *fiber.Ctx) error {
	slug := c.Params("slug")
	flow, err := h.uc.GetFlow(c.UserContext(), slug)
	if err != nil {
		return err
	}

	return c.Status(http.StatusOK).JSON(fiber.Map{
		"data": flowDetailDTO{
			ID:             flow.ID,
			Slug:           flow.Slug,
			Name:           flow.Name,
			DefinitionYAML: flow.DefinitionYAML,
			CreatedAt:      formatTimeUTC(flow.CreatedAt),
			UpdatedAt:      formatTimeUTC(flow.UpdatedAt),
		},
	})
}

// Update handles PUT /api/v1/flows/:slug.
func (h *FlowController) Update(c *fiber.Ctx) error {
	if err := validateMediaType(c.Get("Content-Type"), "application/yaml"); err != nil {
		return err
	}
	body := c.Body()
	if h.maxFlowYAMLBytes > 0 && int64(len(body)) > h.maxFlowYAMLBytes {
		return domain.NewAppError(http.StatusRequestEntityTooLarge, domain.CodePayloadTooLarge, "flow YAML exceeds maximum allowed size", nil)
	}

	slug := c.Params("slug")
	flow, err := h.uc.UpdateFlow(c.UserContext(), slug, body)
	if err != nil {
		return err
	}

	return c.Status(http.StatusOK).JSON(fiber.Map{
		"data": toFlowSummaryDTO(flow),
	})
}

func validateMediaType(headerVal, expected string) error {
	if strings.TrimSpace(headerVal) == "" {
		return domain.NewAppError(http.StatusUnsupportedMediaType, domain.CodeUnsupportedMediaType, "Content-Type must be "+expected, nil)
	}
	mediaType, params, err := mime.ParseMediaType(headerVal)
	if err != nil || !strings.EqualFold(mediaType, expected) {
		return domain.NewAppError(http.StatusUnsupportedMediaType, domain.CodeUnsupportedMediaType, "Content-Type must be "+expected, nil)
	}
	if cs, hasCharset := params["charset"]; hasCharset && !strings.EqualFold(cs, "utf-8") {
		return domain.NewAppError(http.StatusUnsupportedMediaType, domain.CodeUnsupportedMediaType, "Content-Type charset must be utf-8", nil)
	}
	return nil
}

func parsePagination(c *fiber.Ctx) (int, int, error) {
	page := defaultPage
	if rawPage := c.Query("page"); rawPage != "" {
		p, err := strconv.Atoi(rawPage)
		if err != nil || p < 1 {
			return 0, 0, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "page must be an integer >= 1", nil)
		}
		page = p
	}

	limit := defaultLimit
	if rawLimit := c.Query("limit"); rawLimit != "" {
		l, err := strconv.Atoi(rawLimit)
		if err != nil || l < 1 || l > 100 {
			return 0, 0, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "limit must be an integer between 1 and 100", nil)
		}
		limit = l
	}
	return page, limit, nil
}

func toFlowSummaryDTO(f *domain.Flow) flowSummaryDTO {
	return flowSummaryDTO{
		ID:        f.ID,
		Slug:      f.Slug,
		Name:      f.Name,
		CreatedAt: formatTimeUTC(f.CreatedAt),
		UpdatedAt: formatTimeUTC(f.UpdatedAt),
	}
}

func formatTimeUTC(t time.Time) string {
	return t.UTC().Format(rfc3339MillisUTC)
}
