package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/metrics"
	"github.com/lathief/AlurJet/internal/usecases"
)

type stubWebhookRepo struct {
	flows            map[string]bool
	records          map[string]struct{ id, hash, status string }
	activeCount      int
	maxActivePerFlow int
}

func newStubWebhookRepo(maxActive int) *stubWebhookRepo {
	return &stubWebhookRepo{
		flows:            map[string]bool{"order-to-api": true},
		records:          make(map[string]struct{ id, hash, status string }),
		maxActivePerFlow: maxActive,
	}
}

func (s *stubWebhookRepo) IngestWebhook(_ context.Context, p domain.IngestWebhookParams) (*domain.IngestWebhookResult, error) {
	if !s.flows[p.FlowSlug] {
		return nil, domain.ErrFlowNotFound
	}
	key := p.FlowSlug + "\x00" + p.EventID
	if rec, ok := s.records[key]; ok {
		if rec.hash != p.PayloadHash {
			return nil, domain.ErrEventIDConflict
		}
		return &domain.IngestWebhookResult{
			ExecutionID:  rec.id,
			Status:       rec.status,
			Deduplicated: true,
		}, nil
	}
	if s.activeCount >= s.maxActivePerFlow {
		return nil, domain.ErrFlowCapacityExceeded
	}
	s.activeCount++
	s.records[key] = struct{ id, hash, status string }{id: p.PublicID, hash: p.PayloadHash, status: domain.StatusPending}
	return &domain.IngestWebhookResult{
		ExecutionID:  p.PublicID,
		Status:       domain.StatusPending,
		Deduplicated: false,
	}, nil
}

func TestWebhookController_ValidationOrderAndResponses(t *testing.T) {
	orderFixtureHeader := strings.Repeat("a", 32)
	otherFixtureHeader := strings.Repeat("b", 32)

	repo := newStubWebhookRepo(1)
	uc := usecases.NewWebhookUsecase(repo, 1)
	m := metrics.New()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))

	app := NewServer(ServerDeps{
		Logger:          logger,
		HealthUC:        usecases.NewHealthUsecase(fakeHealthChecker{}),
		WebhookUC:       uc,
		Metrics:         m,
		WebhookTokens:   map[string]string{"order-to-api": orderFixtureHeader, "unbound-flow": otherFixtureHeader},
		MaxBodyBytes:    256,
		MaxPayloadBytes: 256,
	})

	t.Run("step 1: wrong, cross-flow, or unbound slug token returns identical 401 before other checks", func(t *testing.T) {
		cases := []struct {
			name  string
			slug  string
			token string
		}{
			{"missing token", "order-to-api", ""},
			{"wrong token", "order-to-api", "wrong-token"},
			{"cross-flow token", "order-to-api", otherFixtureHeader},
			{"slug without binding", "no-binding", orderFixtureHeader},
		}
		var firstMsg string
		for _, tc := range cases {
			// Intentionally invalid Content-Type, oversized body, missing X-Event-ID to verify 401 wins first.
			req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/"+tc.slug, bytes.NewReader(bytes.Repeat([]byte("x"), 300)))
			if tc.token != "" {
				req.Header.Set("X-Webhook-Token", tc.token)
			}
			req.Header.Set("Content-Type", "text/plain")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("%s: app.Test: %v", tc.name, err)
			}
			var env errorEnvelope
			_ = json.NewDecoder(resp.Body).Decode(&env)
			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusUnauthorized || env.Error.Code != domain.CodeUnauthorized {
				t.Fatalf("%s: expected 401 UNAUTHORIZED, got %d %+v", tc.name, resp.StatusCode, env)
			}
			if firstMsg == "" {
				firstMsg = env.Error.Message
			} else if env.Error.Message != firstMsg {
				t.Fatalf("%s: expected identical generic 401 message %q, got %q", tc.name, firstMsg, env.Error.Message)
			}
		}
	})

	t.Run("step 2: invalid Content-Type returns 415 before size and event ID checks", func(t *testing.T) {
		for _, ct := range []string{"", "text/plain", "application/json; charset=iso-8859-1"} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", bytes.NewReader(bytes.Repeat([]byte("x"), 300)))
			req.Header.Set("X-Webhook-Token", orderFixtureHeader)
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("ct=%q: app.Test: %v", ct, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnsupportedMediaType {
				t.Fatalf("ct=%q: expected 415, got %d", ct, resp.StatusCode)
			}
		}
	})

	t.Run("step 3: payload exceeding MaxPayloadBytes returns 413 before event ID check", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", bytes.NewReader(bytes.Repeat([]byte("a"), 257)))
		req.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		var env errorEnvelope
		_ = json.NewDecoder(resp.Body).Decode(&env)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge || env.Error.Code != domain.CodePayloadTooLarge {
			t.Fatalf("expected 413 PAYLOAD_TOO_LARGE, got %d %+v", resp.StatusCode, env)
		}
	})

	t.Run("step 4: missing or invalid X-Event-ID returns 400 INVALID_EVENT_ID", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(`{"a":1,"a":2}`))
		req.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Event-ID", "invalid id")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		var env errorEnvelope
		_ = json.NewDecoder(resp.Body).Decode(&env)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || env.Error.Code != domain.CodeInvalidEventID {
			t.Fatalf("expected 400 INVALID_EVENT_ID, got %d %+v", resp.StatusCode, env)
		}
	})

	t.Run("step 5: duplicate JSON key returns 400 INVALID_JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(`{"a":1,"\u0061":2}`))
		req.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		req.Header.Set("X-Event-ID", "evt-dup-json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		var env errorEnvelope
		_ = json.NewDecoder(resp.Body).Decode(&env)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || env.Error.Code != domain.CodeInvalidJSON {
			t.Fatalf("expected 400 INVALID_JSON, got %d %+v", resp.StatusCode, env)
		}
	})

	t.Run("step 6: valid token for non-imported flow returns 404 FLOW_NOT_FOUND", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/unbound-flow", strings.NewReader(`{"ok":true}`))
		req.Header.Set("X-Webhook-Token", otherFixtureHeader)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Event-ID", "evt-404")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		var env errorEnvelope
		_ = json.NewDecoder(resp.Body).Decode(&env)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || env.Error.Code != domain.CodeFlowNotFound {
			t.Fatalf("expected 404 FLOW_NOT_FOUND, got %d %+v", resp.StatusCode, env)
		}
	})

	t.Run("step 7-8: accept 202, dedup returns same ID even when quota full, diff body returns 409, new event returns 429 with Retry-After: 5", func(t *testing.T) {
		payload := `{"order_id":"ORD-1","total":100}`

		// First ingest -> 202 (fills quota of 1)
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(payload))
		req1.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req1.Header.Set("Content-Type", "application/json")
		req1.Header.Set("X-Event-ID", "evt-1")
		resp1, err := app.Test(req1)
		if err != nil {
			t.Fatalf("ingest 1: %v", err)
		}
		var out1 struct {
			Data webhookIngestDTO `json:"data"`
		}
		_ = json.NewDecoder(resp1.Body).Decode(&out1)
		_ = resp1.Body.Close()
		if resp1.StatusCode != http.StatusAccepted || out1.Data.ExecutionID == "" || out1.Data.Status != domain.StatusPending {
			t.Fatalf("expected 202 pending, got %d %+v", resp1.StatusCode, out1)
		}

		// Duplicate JSON key with known event ID must still return 400 before dedup
		reqDupKey := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(`{"x":1,"x":2}`))
		reqDupKey.Header.Set("X-Webhook-Token", orderFixtureHeader)
		reqDupKey.Header.Set("Content-Type", "application/json")
		reqDupKey.Header.Set("X-Event-ID", "evt-1")
		respDupKey, err := app.Test(reqDupKey)
		if err != nil {
			t.Fatalf("dup key on known evt: %v", err)
		}
		_ = respDupKey.Body.Close()
		if respDupKey.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 before dedup, got %d", respDupKey.StatusCode)
		}

		// Identical retry while quota is full -> still 202 with same ID
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(payload))
		req2.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("X-Event-ID", "evt-1")
		resp2, err := app.Test(req2)
		if err != nil {
			t.Fatalf("ingest dedup: %v", err)
		}
		var out2 struct {
			Data webhookIngestDTO `json:"data"`
		}
		_ = json.NewDecoder(resp2.Body).Decode(&out2)
		_ = resp2.Body.Close()
		if resp2.StatusCode != http.StatusAccepted || out2.Data.ExecutionID != out1.Data.ExecutionID {
			t.Fatalf("expected dedup 202 same ID %q, got %d %+v", out1.Data.ExecutionID, resp2.StatusCode, out2)
		}

		// Same event ID with different whitespace -> 409 EVENT_ID_CONFLICT
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(payload+" "))
		req3.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req3.Header.Set("Content-Type", "application/json")
		req3.Header.Set("X-Event-ID", "evt-1")
		resp3, err := app.Test(req3)
		if err != nil {
			t.Fatalf("ingest conflict: %v", err)
		}
		var env3 errorEnvelope
		_ = json.NewDecoder(resp3.Body).Decode(&env3)
		_ = resp3.Body.Close()
		if resp3.StatusCode != http.StatusConflict || env3.Error.Code != domain.CodeEventIDConflict {
			t.Fatalf("expected 409 EVENT_ID_CONFLICT, got %d %+v", resp3.StatusCode, env3)
		}

		// New event while quota full -> 429 FLOW_CAPACITY_EXCEEDED + Retry-After: 5
		req4 := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/order-to-api", strings.NewReader(payload))
		req4.Header.Set("X-Webhook-Token", orderFixtureHeader)
		req4.Header.Set("Content-Type", "application/json")
		req4.Header.Set("X-Event-ID", "evt-2")
		resp4, err := app.Test(req4)
		if err != nil {
			t.Fatalf("ingest quota: %v", err)
		}
		var env4 errorEnvelope
		_ = json.NewDecoder(resp4.Body).Decode(&env4)
		_ = resp4.Body.Close()
		if resp4.StatusCode != http.StatusTooManyRequests || env4.Error.Code != domain.CodeFlowCapacityExceeded {
			t.Fatalf("expected 429 FLOW_CAPACITY_EXCEEDED, got %d %+v", resp4.StatusCode, env4)
		}
		if got := resp4.Header.Get("Retry-After"); got != "5" {
			t.Fatalf("expected Retry-After: 5, got %q", got)
		}
	})
}
