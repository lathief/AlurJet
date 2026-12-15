package usecases

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
)

type fakeExecutionRepo struct {
	called bool
	params domain.IngestWebhookParams
	result *domain.IngestWebhookResult
	err    error
}

func (f *fakeExecutionRepo) IngestWebhook(_ context.Context, params domain.IngestWebhookParams) (*domain.IngestWebhookResult, error) {
	f.called = true
	f.params = params
	return f.result, f.err
}

func TestValidateEventID(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{"order-001", true},
		{"EVT_123.abc:xyz!~", true},
		{strings.Repeat("a", 128), true},
		{"", false},
		{strings.Repeat("a", 129), false},
		{"has space", false},
		{" leading", false},
		{"trailing ", false},
		{"tab\tid", false},
		{"newline\nid", false},
		{"non-ascii-é", false},
		{"ctrl\x1fid", false},
		{"del\x7fid", false},
	}
	for _, tc := range tests {
		if got := ValidateEventID(tc.id); got != tc.want {
			t.Errorf("ValidateEventID(%q) = %v, want %v", tc.id, got, tc.want)
		}
	}
}

func TestWebhookUsecase_IngestWebhook(t *testing.T) {
	t.Run("rejects invalid event ID before touching repo", func(t *testing.T) {
		repo := &fakeExecutionRepo{}
		uc := NewWebhookUsecase(repo, 250)

		_, err := uc.IngestWebhook(context.Background(), "order-to-api", "bad id", []byte(`{"a":1}`))
		var appErr *domain.AppError
		if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusBadRequest || appErr.Code != domain.CodeInvalidEventID {
			t.Fatalf("expected 400 INVALID_EVENT_ID, got %v", err)
		}
		if repo.called {
			t.Fatalf("repo should not be called on invalid event ID")
		}
	})

	t.Run("rejects duplicate JSON keys before touching repo", func(t *testing.T) {
		repo := &fakeExecutionRepo{}
		uc := NewWebhookUsecase(repo, 250)

		_, err := uc.IngestWebhook(context.Background(), "order-to-api", "evt-1", []byte(`{"a":1,"a":2}`))
		var appErr *domain.AppError
		if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusBadRequest || appErr.Code != domain.CodeInvalidJSON {
			t.Fatalf("expected 400 INVALID_JSON, got %v", err)
		}
		if repo.called {
			t.Fatalf("repo should not be called on invalid JSON")
		}
	})

	t.Run("hashes exact raw bytes without re-serialization", func(t *testing.T) {
		repo := &fakeExecutionRepo{
			result: &domain.IngestWebhookResult{ExecutionID: "uuid-1", Status: domain.StatusPending},
		}
		uc := NewWebhookUsecase(repo, 250)

		raw := []byte("  { \"total\" : 9007199254740993 }  ")
		wantSum := sha256.Sum256(raw)
		wantHash := hex.EncodeToString(wantSum[:])

		res, err := uc.IngestWebhook(context.Background(), "order-to-api", "evt-1", raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.ExecutionID != "uuid-1" || res.Status != domain.StatusPending {
			t.Fatalf("unexpected result: %+v", res)
		}
		if repo.params.PayloadJSON != string(raw) {
			t.Fatalf("payload was modified: got %q, want %q", repo.params.PayloadJSON, string(raw))
		}
		if repo.params.PayloadHash != wantHash {
			t.Fatalf("hash mismatch: got %q, want %q", repo.params.PayloadHash, wantHash)
		}
		if len(repo.params.PublicID) != 36 {
			t.Fatalf("expected 36-char UUID public_id, got %q", repo.params.PublicID)
		}
	})

	t.Run("maps repository errors to domain HTTP AppErrors", func(t *testing.T) {
		cases := []struct {
			repoErr    error
			wantStatus int
			wantCode   string
		}{
			{domain.ErrFlowNotFound, http.StatusNotFound, domain.CodeFlowNotFound},
			{domain.ErrEventIDConflict, http.StatusConflict, domain.CodeEventIDConflict},
			{domain.ErrFlowCapacityExceeded, http.StatusTooManyRequests, domain.CodeFlowCapacityExceeded},
			{errors.New("db boom"), http.StatusInternalServerError, domain.CodeInternalError},
		}
		for _, tc := range cases {
			repo := &fakeExecutionRepo{err: tc.repoErr}
			uc := NewWebhookUsecase(repo, 250)
			_, err := uc.IngestWebhook(context.Background(), "order-to-api", "evt-1", []byte(`{"ok":true}`))
			var appErr *domain.AppError
			if !errors.As(err, &appErr) || appErr.HTTPStatus != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("repoErr=%v: got %v, want %d %s", tc.repoErr, err, tc.wantStatus, tc.wantCode)
			}
		}
	})
}
