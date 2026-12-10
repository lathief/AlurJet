package usecases

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

type memFlowRepo struct {
	flows map[string]*domain.Flow
	seq   uint64
}

func newMemFlowRepo() *memFlowRepo {
	return &memFlowRepo{flows: make(map[string]*domain.Flow)}
}

func (m *memFlowRepo) Create(_ context.Context, flow *domain.Flow) error {
	if _, exists := m.flows[flow.Slug]; exists {
		return domain.ErrFlowSlugConflict
	}
	m.seq++
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	flow.ID = m.seq
	flow.CreatedAt = now
	flow.UpdatedAt = now
	cp := *flow
	m.flows[flow.Slug] = &cp
	return nil
}

func (m *memFlowRepo) GetBySlug(_ context.Context, slug string) (*domain.Flow, error) {
	f, ok := m.flows[slug]
	if !ok {
		return nil, domain.ErrFlowNotFound
	}
	cp := *f
	return &cp, nil
}

func (m *memFlowRepo) List(_ context.Context, _, _ int) (*domain.FlowListResult, error) {
	items := make([]domain.FlowSummary, 0, len(m.flows))
	for _, f := range m.flows {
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

func (m *memFlowRepo) UpdateBySlug(_ context.Context, flow *domain.Flow) error {
	existing, ok := m.flows[flow.Slug]
	if !ok {
		return domain.ErrFlowNotFound
	}
	flow.ID = existing.ID
	flow.CreatedAt = existing.CreatedAt
	flow.UpdatedAt = existing.CreatedAt.Add(time.Minute)
	cp := *flow
	m.flows[flow.Slug] = &cp
	return nil
}

func testFlowCompileOpts() engine.CompileOptions {
	return engine.CompileOptions{
		AllowedOrigins:    []string{"http://mock-api:8081"},
		DevPrivateOrigin:  "http://mock-api:8081",
		MaxFlowYAMLBytes:  65536,
		MaxAttemptTimeout: 15 * time.Second,
		LookupEnv: func(name string) (string, bool, error) {
			if name == "ALURJET_FLOW_TARGET_URL" {
				return "http://mock-api:8081", true, nil
			}
			return "", false, nil
		},
	}
}

const sampleValidYAML = `apiVersion: alurjet/v1
kind: Flow
metadata:
  name: Order to API
  slug: order-to-api
spec:
  trigger:
    type: webhook
  steps:
    - id: forward
      type: http
      method: POST
      url: "${ALURJET_FLOW_TARGET_URL}/orders"
`

func TestFlowUsecase_CRUD(t *testing.T) {
	ctx := context.Background()
	repo := newMemFlowRepo()
	uc := NewFlowUsecase(repo, testFlowCompileOpts())

	created, err := uc.CreateFlow(ctx, []byte(sampleValidYAML))
	if err != nil {
		t.Fatalf("CreateFlow failed: %v", err)
	}
	if created.ID != 1 || created.Slug != "order-to-api" {
		t.Fatalf("unexpected created flow: %+v", created)
	}

	// Duplicate slug returns 409
	_, err = uc.CreateFlow(ctx, []byte(sampleValidYAML))
	var appErr *domain.AppError
	if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusConflict || appErr.Code != domain.CodeFlowSlugConflict {
		t.Fatalf("expected 409 FLOW_SLUG_CONFLICT, got %v", err)
	}

	// Update with mismatched URL slug returns 422
	_, err = uc.UpdateFlow(ctx, "different-slug", []byte(sampleValidYAML))
	if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusUnprocessableEntity || appErr.Code != domain.CodeInvalidFlow {
		t.Fatalf("expected 422 INVALID_FLOW, got %v", err)
	}

	// Update missing slug returns 404
	missingYAML := `apiVersion: alurjet/v1
kind: Flow
metadata:
  name: Missing
  slug: missing-flow
spec:
  trigger:
    type: webhook
  steps:
    - id: forward
      type: http
      method: POST
      url: "${ALURJET_FLOW_TARGET_URL}/orders"
`
	_, err = uc.UpdateFlow(ctx, "missing-flow", []byte(missingYAML))
	if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusNotFound || appErr.Code != domain.CodeFlowNotFound {
		t.Fatalf("expected 404 FLOW_NOT_FOUND, got %v", err)
	}

	// Update existing flow succeeds
	updated, err := uc.UpdateFlow(ctx, "order-to-api", []byte(sampleValidYAML))
	if err != nil {
		t.Fatalf("UpdateFlow failed: %v", err)
	}
	if !updated.UpdatedAt.After(updated.CreatedAt) {
		t.Fatalf("expected UpdatedAt > CreatedAt")
	}

	// GetFlow returns stored definition
	got, err := uc.GetFlow(ctx, "order-to-api")
	if err != nil || got.DefinitionYAML != sampleValidYAML {
		t.Fatalf("GetFlow mismatch: err=%v", err)
	}

	// ListFlows validates pagination bounds
	if _, err := uc.ListFlows(ctx, 0, 20); !errors.As(err, &appErr) || appErr.Code != domain.CodeInvalidParameter {
		t.Fatalf("expected INVALID_PARAMETER for page=0, got %v", err)
	}
	if _, err := uc.ListFlows(ctx, 1, 101); !errors.As(err, &appErr) || appErr.Code != domain.CodeInvalidParameter {
		t.Fatalf("expected INVALID_PARAMETER for limit=101, got %v", err)
	}
}
