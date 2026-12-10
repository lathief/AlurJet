package usecases

import (
	"context"
	"errors"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
)

type fakeHealthChecker struct {
	err error
}

func (f fakeHealthChecker) CheckHealth(_ context.Context) error {
	return f.err
}

func TestHealthUsecase_Check(t *testing.T) {
	tests := []struct {
		name      string
		checkErr  error
		wantErr   bool
		wantIsErr error
	}{
		{
			name:     "healthy database",
			checkErr: nil,
			wantErr:  false,
		},
		{
			name:      "database unavailable",
			checkErr:  domain.ErrDatabaseUnavailable,
			wantErr:   true,
			wantIsErr: domain.ErrDatabaseUnavailable,
		},
		{
			name:      "dirty migration state",
			checkErr:  domain.ErrMigrationDirty,
			wantErr:   true,
			wantIsErr: domain.ErrMigrationDirty,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := NewHealthUsecase(fakeHealthChecker{err: tc.checkErr})
			err := uc.Check(context.Background())
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if tc.wantIsErr != nil && !errors.Is(err, tc.wantIsErr) {
					t.Fatalf("expected errors.Is(%v), got %v", tc.wantIsErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected nil error, got %v", err)
			}
		})
	}
}
