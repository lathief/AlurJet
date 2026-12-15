package controllers

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v2"

	"github.com/lathief/AlurJet/internal/domain"
)

// AdminAuthMiddleware validates Authorization: Bearer <ALURJET_ADMIN_API_KEY> using constant-time comparison.
func AdminAuthMiddleware(adminAPIKey string) fiber.Handler {
	expected := []byte(adminAPIKey)
	return func(c *fiber.Ctx) error {
		header := c.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(header, prefix) {
			return domain.NewAppError(http.StatusUnauthorized, domain.CodeUnauthorized, "unauthorized", nil)
		}
		provided := []byte(strings.TrimPrefix(header, prefix))
		if len(provided) == 0 || subtle.ConstantTimeCompare(provided, expected) != 1 {
			return domain.NewAppError(http.StatusUnauthorized, domain.CodeUnauthorized, "unauthorized", nil)
		}
		return c.Next()
	}
}

// WebhookAuthMiddleware validates X-Webhook-Token bound to the route :slug using constant-time comparison.
// Missing slug bindings and mismatched tokens return the identical generic 401 UNAUTHORIZED response.
func WebhookAuthMiddleware(tokens map[string]string, onUnauthorized func()) fiber.Handler {
	return func(c *fiber.Ctx) error {
		slug := c.Params("slug")
		expected, bound := tokens[slug]
		provided := c.Get("X-Webhook-Token")
		if !bound || len(expected) == 0 || len(provided) == 0 ||
			subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			if onUnauthorized != nil {
				onUnauthorized()
			}
			return domain.NewAppError(http.StatusUnauthorized, domain.CodeUnauthorized, "unauthorized", nil)
		}
		return c.Next()
	}
}
