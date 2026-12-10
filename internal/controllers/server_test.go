package controllers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/usecases"
)

type fakeHealthChecker struct{ err error }

func (f fakeHealthChecker) CheckHealth(_ context.Context) error { return f.err }

func TestServer_HealthzAndRequestID(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	t.Run("healthy returns 200 and propagates X-Request-ID", func(t *testing.T) {
		app := NewServer(ServerDeps{
			Logger:       logger,
			HealthUC:     usecases.NewHealthUsecase(fakeHealthChecker{}),
			MaxBodyBytes: 1048576,
		})
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set("X-Request-ID", "req-custom-123")

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("X-Request-ID"); got != "req-custom-123" {
			t.Fatalf("expected X-Request-ID req-custom-123, got %q", got)
		}
		var body map[string]string
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		if body["status"] != "ok" {
			t.Fatalf("expected status ok, got %v", body)
		}
	})

	t.Run("unhealthy returns 503 with error envelope and generated X-Request-ID", func(t *testing.T) {
		app := NewServer(ServerDeps{
			Logger:       logger,
			HealthUC:     usecases.NewHealthUsecase(fakeHealthChecker{err: domain.ErrDatabaseUnavailable}),
			MaxBodyBytes: 1048576,
		})
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)

		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test failed: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("X-Request-ID"); got == "" {
			t.Fatalf("expected generated X-Request-ID header")
		}
		var env errorEnvelope
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		if env.Error.Code != domain.CodeInternalError {
			t.Fatalf("expected code %s, got %s", domain.CodeInternalError, env.Error.Code)
		}
	})
}
