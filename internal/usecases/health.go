package usecases

import (
	"context"
	"fmt"

	"github.com/lathief/AlurJet/internal/domain"
)

// HealthUsecase checks service readiness against the backing database.
type HealthUsecase struct {
	checker domain.HealthChecker
}

// NewHealthUsecase constructs a HealthUsecase.
func NewHealthUsecase(checker domain.HealthChecker) *HealthUsecase {
	return &HealthUsecase{checker: checker}
}

// Check verifies the database connection and migration state.
func (u *HealthUsecase) Check(ctx context.Context) error {
	if err := u.checker.CheckHealth(ctx); err != nil {
		return fmt.Errorf("health check failed: %w", err)
	}
	return nil
}
