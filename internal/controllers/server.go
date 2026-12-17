package controllers

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/fiber/v2/middleware/requestid"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/metrics"
	"github.com/lathief/AlurJet/internal/usecases"
)

const (
	requestIDHeader      = "X-Request-ID"
	capacityRetryAfter   = "5"
	fiberBodyLimitBuffer = 64 * 1024
)

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ServerDeps bundles dependencies wired into the Fiber HTTP server via manual DI.
type ServerDeps struct {
	Logger           *slog.Logger
	HealthUC         *usecases.HealthUsecase
	FlowUC           *usecases.FlowUsecase
	WebhookUC        *usecases.WebhookUsecase
	ExecutionUC      *usecases.ExecutionUsecase
	Metrics          *metrics.Metrics
	AdminAPIKey      string
	WebhookTokens    map[string]string
	MaxBodyBytes     int
	MaxFlowYAMLBytes int64
	MaxPayloadBytes  int64
}

// NewServer constructs the Fiber HTTP server with standard middleware, error envelope, and API routes.
func NewServer(deps ServerDeps) *fiber.App {
	logger := deps.Logger
	bodyLimit := deps.MaxBodyBytes
	if bodyLimit > 0 && bodyLimit < math.MaxInt-fiberBodyLimitBuffer {
		// Small headroom lets route middleware enforce auth/Content-Type order before exact handler 413 checks.
		bodyLimit += fiberBodyLimitBuffer
	}
	app := fiber.New(fiber.Config{
		DisableStartupMessage: true,
		BodyLimit:             bodyLimit,
		ErrorHandler:          errorHandler(logger),
	})

	app.Use(recover.New())
	app.Use(requestid.New(requestid.Config{
		Header: requestIDHeader,
	}))
	app.Use(requestLogger(logger))

	app.Get("/healthz", func(c *fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.UserContext(), time.Second)
		defer cancel()

		if err := deps.HealthUC.Check(ctx); err != nil {
			logger.Error("healthz check failed",
				"event", "healthz_failed",
				"request_id", requestIDFromCtx(c),
				"error_code", domain.CodeInternalError,
			)
			return c.Status(http.StatusServiceUnavailable).JSON(errorEnvelope{
				Error: errorBody{
					Code:    domain.CodeInternalError,
					Message: "database unavailable",
				},
			})
		}

		return c.Status(http.StatusOK).JSON(fiber.Map{"status": "ok"})
	})

	// Scope AdminAuthMiddleware directly to management routes so Fiber's /api/v1 group
	// prefix cannot intercept /api/v1/webhooks/:slug.
	adminAuth := AdminAuthMiddleware(deps.AdminAPIKey)
	if deps.FlowUC != nil {
		flowCtrl := NewFlowController(deps.FlowUC, deps.MaxFlowYAMLBytes)
		app.Post("/api/v1/flows", adminAuth, flowCtrl.Create)
		app.Get("/api/v1/flows", adminAuth, flowCtrl.List)
		app.Get("/api/v1/flows/:slug", adminAuth, flowCtrl.GetBySlug)
		app.Put("/api/v1/flows/:slug", adminAuth, flowCtrl.Update)
	}
	if deps.ExecutionUC != nil {
		execCtrl := NewExecutionController(deps.ExecutionUC, logger)
		app.Get("/api/v1/executions", adminAuth, execCtrl.List)
		app.Get("/api/v1/executions/:id", adminAuth, execCtrl.GetByID)
		app.Post("/api/v1/executions/:id/replay", adminAuth, execCtrl.Replay)
	}

	if deps.WebhookUC != nil {
		webhookCtrl := NewWebhookController(deps.WebhookUC, logger, deps.Metrics, deps.MaxPayloadBytes)
		var onUnauth func()
		if deps.Metrics != nil {
			onUnauth = func() { deps.Metrics.IngestTotal.WithLabelValues("unauthorized").Inc() }
		}
		app.Post("/api/v1/webhooks/:slug", WebhookAuthMiddleware(deps.WebhookTokens, onUnauth), webhookCtrl.Ingest)
	}

	return app
}

func requestLogger(logger *slog.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		status := c.Response().StatusCode()
		errorCode := ""
		if err != nil {
			var appErr *domain.AppError
			var fibErr *fiber.Error
			switch {
			case errors.As(err, &appErr):
				status = appErr.HTTPStatus
				errorCode = appErr.Code
			case errors.As(err, &fibErr):
				status = fibErr.Code
				switch fibErr.Code {
				case http.StatusNotFound:
					errorCode = "NOT_FOUND"
				case http.StatusRequestEntityTooLarge:
					errorCode = domain.CodePayloadTooLarge
				case http.StatusMethodNotAllowed:
					errorCode = "METHOD_NOT_ALLOWED"
				default:
					errorCode = domain.CodeInternalError
				}
			default:
				status = http.StatusInternalServerError
				errorCode = domain.CodeInternalError
			}
		}

		attrs := []any{
			"event", "http_request",
			"request_id", requestIDFromCtx(c),
			"method", c.Method(),
			"path", c.Path(),
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		}
		if errorCode != "" {
			attrs = append(attrs, "error_code", errorCode)
		}
		logger.Info("http request", attrs...)
		return err
	}
}

func errorHandler(logger *slog.Logger) fiber.ErrorHandler {
	return func(c *fiber.Ctx, err error) error {
		var appErr *domain.AppError
		if errors.As(err, &appErr) {
			if appErr.Code == domain.CodeFlowCapacityExceeded {
				c.Set("Retry-After", capacityRetryAfter)
			}
			return c.Status(appErr.HTTPStatus).JSON(errorEnvelope{
				Error: errorBody{
					Code:    appErr.Code,
					Message: appErr.Message,
				},
			})
		}

		var fibErr *fiber.Error
		if errors.As(err, &fibErr) {
			code := domain.CodeInternalError
			msg := fibErr.Message
			switch fibErr.Code {
			case http.StatusNotFound:
				code = "NOT_FOUND"
				msg = "resource not found"
			case http.StatusRequestEntityTooLarge:
				code = domain.CodePayloadTooLarge
				msg = "payload exceeds maximum allowed size"
			case http.StatusMethodNotAllowed:
				code = "METHOD_NOT_ALLOWED"
				msg = "method not allowed"
			}
			return c.Status(fibErr.Code).JSON(errorEnvelope{
				Error: errorBody{
					Code:    code,
					Message: msg,
				},
			})
		}

		logger.Error("unhandled http error",
			"event", "http_unhandled_error",
			"request_id", requestIDFromCtx(c),
			"error_code", domain.CodeInternalError,
		)
		return c.Status(http.StatusInternalServerError).JSON(errorEnvelope{
			Error: errorBody{
				Code:    domain.CodeInternalError,
				Message: "internal server error",
			},
		})
	}
}

func requestIDFromCtx(c *fiber.Ctx) string {
	if v, ok := c.Locals("requestid").(string); ok {
		return v
	}
	return c.GetRespHeader(requestIDHeader)
}
