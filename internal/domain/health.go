package domain

import "context"

// HealthChecker verifies database reachability and migration readiness.
type HealthChecker interface {
	CheckHealth(ctx context.Context) error
}
