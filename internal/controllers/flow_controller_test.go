package controllers

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
	"github.com/lathief/AlurJet/internal/usecases"
)

type stubFlowRepo struct {
	flows map[string]*domain.Flow
	seq   uint64
}

func newStubFlowRepo() *stubFlowRepo {
	return &stubFlowRepo{flows: make(map[string]*domain.Flow)}
}

func (s *stubFlowRepo) Create(_ context.Context, flow *domain.Flow) error {
	if _, ok := s.flows[flow.Slug]; ok {
		return domain.ErrFlowSlugConflict
	}
	s.seq++
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	flow.ID = s.seq
	flow.CreatedAt = now
	flow.UpdatedAt = now
	cp := *flow
	s.flows[flow.Slug] = &cp
	return nil
}

func (s *stubFlowRepo) GetBySlug(_ context.Context, slug string) (*domain.Flow, error) {
	f, ok := s.flows[slug]
	if !ok {
		return nil, domain.ErrFlowNotFound
	}
	cp := *f
	return &cp, nil
}

func (s *stubFlowRepo) List(_ context.Context, _, _ int) (*domain.FlowListResult, error) {
	items := make([]domain.FlowSummary, 0, len(s.flows))
	for _, f := range s.flows {
		items = append(items, domain.FlowSummary{
			ID:        f.ID,
			Slug:      f.Slug,
			Name:      f.Name,
			CreatedAt: f.CreatedAt,
			UpdatedAt: f.UpdatedAt,
		})
	}
	return &domain.FlowListResult{Items: items, Total: int64(len(items))}, nil
}

func (s *stubFlowRepo) UpdateBySlug(_ context.Context, flow *domain.Flow) error {
	existing, ok := s.flows[flow.Slug]
	if !ok {
		return domain.ErrFlowNotFound
	}
	flow.ID = existing.ID
	flow.CreatedAt = existing.CreatedAt
	flow.UpdatedAt = existing.CreatedAt.Add(time.Second)
	cp := *flow
	s.flows[flow.Slug] = &cp
	return nil
}

func TestFlowController_Endpoints(t *testing.T) {
	const adminKey = "admin-test-key-at-least-32-characters-01"
	const targetSecret = "super-secret-header-token-value-123456"

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	repo := newStubFlowRepo()
	flowUC := usecases.NewFlowUsecase(repo, engine.CompileOptions{
		AllowedOrigins:    []string{"http://mock-api:8081"},
		DevPrivateOrigin:  "http://mock-api:8081",
		MaxFlowYAMLBytes:  4096,
		MaxAttemptTimeout: 15 * time.Second,
		LookupEnv: func(name string) (string, bool, error) {
			switch name {
			case "ALURJET_FLOW_TARGET_URL":
				return "http://mock-api:8081", true, nil
			case "ALURJET_FLOW_TARGET_TOKEN":
				return targetSecret, true, nil
			default:
				return "", false, nil
			}
		},
	})

	app := NewServer(ServerDeps{
		Logger:           logger,
		HealthUC:         usecases.NewHealthUsecase(fakeHealthChecker{}),
		FlowUC:           flowUC,
		AdminAPIKey:      adminKey,
		MaxBodyBytes:     1048576,
		MaxFlowYAMLBytes: 4096,
	})

	authFixture, err := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "order-to-api-auth.yaml"))
	if err != nil {
		t.Fatalf("read auth fixture: %v", err)
	}

	t.Run("missing or wrong admin key returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/flows", nil)
		req.Header.Set("Authorization", "Bearer wrong-key")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", resp.StatusCode)
		}
	})

	t.Run("unsupported Content-Type or non-utf8 charset returns 415", func(t *testing.T) {
		for _, ct := range []string{"application/json", "application/yaml; charset=latin1", ""} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/flows", bytes.NewReader(authFixture))
			req.Header.Set("Authorization", "Bearer "+adminKey)
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnsupportedMediaType {
				t.Fatalf("Content-Type %q: expected 415, got %d", ct, resp.StatusCode)
			}
		}
	})

	t.Run("oversized YAML returns 413", func(t *testing.T) {
		huge := bytes.Repeat([]byte("a"), 4097)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/flows", bytes.NewReader(huge))
		req.Header.Set("Authorization", "Bearer "+adminKey)
		req.Header.Set("Content-Type", "application/yaml")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413, got %d", resp.StatusCode)
		}
	})

	t.Run("create with charset=utf-8 returns 201, duplicate returns 409, detail hides secrets", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/flows", bytes.NewReader(authFixture))
		req.Header.Set("Authorization", "Bearer "+adminKey)
		req.Header.Set("Content-Type", "application/yaml; charset=utf-8")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", resp.StatusCode, string(body))
		}
		if strings.Contains(string(body), targetSecret) {
			t.Fatalf("create response leaked secret")
		}

		// Duplicate POST -> 409
		dupReq := httptest.NewRequest(http.MethodPost, "/api/v1/flows", bytes.NewReader(authFixture))
		dupReq.Header.Set("Authorization", "Bearer "+adminKey)
		dupReq.Header.Set("Content-Type", "application/yaml")
		dupResp, err := app.Test(dupReq)
		if err != nil {
			t.Fatalf("app.Test dup: %v", err)
		}
		_ = dupResp.Body.Close()
		if dupResp.StatusCode != http.StatusConflict {
			t.Fatalf("expected 409, got %d", dupResp.StatusCode)
		}

		// GET detail -> 200, contains definition_yaml, never compiled_definition_json or secret
		detReq := httptest.NewRequest(http.MethodGet, "/api/v1/flows/order-to-api-auth", nil)
		detReq.Header.Set("Authorization", "Bearer "+adminKey)
		detResp, err := app.Test(detReq)
		if err != nil {
			t.Fatalf("app.Test detail: %v", err)
		}
		detBody, _ := io.ReadAll(detResp.Body)
		_ = detResp.Body.Close()
		if detResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", detResp.StatusCode, string(detBody))
		}
		if strings.Contains(string(detBody), "compiled_definition_json") || strings.Contains(string(detBody), targetSecret) {
			t.Fatalf("detail response leaked compiled definition or secret: %s", string(detBody))
		}
	})

	t.Run("list returns paginated meta and rejects invalid pagination with 400", func(t *testing.T) {
		badReq := httptest.NewRequest(http.MethodGet, "/api/v1/flows?page=0", nil)
		badReq.Header.Set("Authorization", "Bearer "+adminKey)
		badResp, err := app.Test(badReq)
		if err != nil {
			t.Fatalf("app.Test bad page: %v", err)
		}
		_ = badResp.Body.Close()
		if badResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", badResp.StatusCode)
		}

		okReq := httptest.NewRequest(http.MethodGet, "/api/v1/flows?page=1&limit=10", nil)
		okReq.Header.Set("Authorization", "Bearer "+adminKey)
		okResp, err := app.Test(okReq)
		if err != nil {
			t.Fatalf("app.Test list: %v", err)
		}
		defer func() { _ = okResp.Body.Close() }()
		if okResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", okResp.StatusCode)
		}
		var out struct {
			Data []flowSummaryDTO `json:"data"`
			Meta paginationMeta   `json:"meta"`
		}
		if err := json.NewDecoder(okResp.Body).Decode(&out); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		if out.Meta.Total != 1 || len(out.Data) != 1 {
			t.Fatalf("unexpected list result: %+v", out)
		}
	})

	t.Run("PUT updates existing flow, rejects slug mismatch with 422, missing with 404", func(t *testing.T) {
		mismatchReq := httptest.NewRequest(http.MethodPut, "/api/v1/flows/other-slug", bytes.NewReader(authFixture))
		mismatchReq.Header.Set("Authorization", "Bearer "+adminKey)
		mismatchReq.Header.Set("Content-Type", "application/yaml")
		mismatchResp, err := app.Test(mismatchReq)
		if err != nil {
			t.Fatalf("app.Test mismatch: %v", err)
		}
		_ = mismatchResp.Body.Close()
		if mismatchResp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422, got %d", mismatchResp.StatusCode)
		}

		okReq := httptest.NewRequest(http.MethodPut, "/api/v1/flows/order-to-api-auth", bytes.NewReader(authFixture))
		okReq.Header.Set("Authorization", "Bearer "+adminKey)
		okReq.Header.Set("Content-Type", "application/yaml")
		okResp, err := app.Test(okReq)
		if err != nil {
			t.Fatalf("app.Test put: %v", err)
		}
		_ = okResp.Body.Close()
		if okResp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200, got %d", okResp.StatusCode)
		}

		notFoundReq := httptest.NewRequest(http.MethodGet, "/api/v1/flows/does-not-exist", nil)
		notFoundReq.Header.Set("Authorization", "Bearer "+adminKey)
		notFoundResp, err := app.Test(notFoundReq)
		if err != nil {
			t.Fatalf("app.Test 404: %v", err)
		}
		_ = notFoundResp.Body.Close()
		if notFoundResp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", notFoundResp.StatusCode)
		}
	})
}
