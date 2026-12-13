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
