package usecases

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/lathief/AlurJet/internal/domain"
	"github.com/lathief/AlurJet/internal/engine"
)

// FlowUsecase orchestrates flow compilation and persistence without framework or DB driver coupling.
type FlowUsecase struct {
	repo        domain.FlowRepository
	compileOpts engine.CompileOptions
}

// NewFlowUsecase constructs a FlowUsecase.
func NewFlowUsecase(repo domain.FlowRepository, compileOpts engine.CompileOptions) *FlowUsecase {
	return &FlowUsecase{
		repo:        repo,
		compileOpts: compileOpts,
	}
}

// CreateFlow compiles raw YAML and stores a new flow.
func (u *FlowUsecase) CreateFlow(ctx context.Context, rawYAML []byte) (*domain.Flow, error) {
	compiled, compiledJSON, err := engine.Compile(rawYAML, u.compileOpts)
	if err != nil {
		return nil, err
	}

	flow := &domain.Flow{
		Slug:                   compiled.Slug,
		Name:                   compiled.Name,
		DefinitionYAML:         string(rawYAML),
		CompiledDefinitionJSON: compiledJSON,
	}

	if err := u.repo.Create(ctx, flow); err != nil {
		if errors.Is(err, domain.ErrFlowSlugConflict) {
			return nil, domain.NewAppError(http.StatusConflict, domain.CodeFlowSlugConflict, "flow slug already exists", err)
		}
		return nil, domain.InternalError(fmt.Errorf("create flow: %w", err))
	}
	return flow, nil
}

// ListFlows returns a paginated list of flow summaries.
func (u *FlowUsecase) ListFlows(ctx context.Context, page, limit int) (*domain.FlowListResult, error) {
	if page < 1 {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "page must be >= 1", nil)
	}
	if limit < 1 || limit > 100 {
		return nil, domain.NewAppError(http.StatusBadRequest, domain.CodeInvalidParameter, "limit must be between 1 and 100", nil)
	}

	res, err := u.repo.List(ctx, page, limit)
	if err != nil {
		return nil, domain.InternalError(fmt.Errorf("list flows: %w", err))
	}
	return res, nil
}

// GetFlow returns the full flow definition (original YAML, never compiled secrets) by slug.
func (u *FlowUsecase) GetFlow(ctx context.Context, slug string) (*domain.Flow, error) {
	flow, err := u.repo.GetBySlug(ctx, slug)
	if err != nil {
		if errors.Is(err, domain.ErrFlowNotFound) {
			return nil, domain.NewAppError(http.StatusNotFound, domain.CodeFlowNotFound, "flow not found", err)
		}
		return nil, domain.InternalError(fmt.Errorf("get flow: %w", err))
	}
	return flow, nil
}

// UpdateFlow validates and replaces the YAML and compiled definition of an existing flow.
func (u *FlowUsecase) UpdateFlow(ctx context.Context, slug string, rawYAML []byte) (*domain.Flow, error) {
	compiled, compiledJSON, err := engine.Compile(rawYAML, u.compileOpts)
	if err != nil {
		return nil, err
	}
	if compiled.Slug != slug {
		return nil, domain.NewAppError(
			http.StatusUnprocessableEntity,
			domain.CodeInvalidFlow,
			fmt.Sprintf("metadata.slug (%q) does not match URL slug (%q)", compiled.Slug, slug),
			nil,
		)
	}

	flow := &domain.Flow{
		Slug:                   slug,
		Name:                   compiled.Name,
		DefinitionYAML:         string(rawYAML),
		CompiledDefinitionJSON: compiledJSON,
	}

	if err := u.repo.UpdateBySlug(ctx, flow); err != nil {
		if errors.Is(err, domain.ErrFlowNotFound) {
			return nil, domain.NewAppError(http.StatusNotFound, domain.CodeFlowNotFound, "flow not found", err)
		}
		return nil, domain.InternalError(fmt.Errorf("update flow: %w", err))
	}
	return flow, nil
}
