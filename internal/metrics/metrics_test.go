package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lathief/AlurJet/internal/domain"
)

type stubChecker struct{ err error }

func (s stubChecker) CheckHealth(_ context.Context) error { return s.err }

func TestMetricsAndHealthHandler(t *testing.T) {
	m := New()
	m.Executions.WithLabelValues("pending").Set(3)
	m.IngestTotal.WithLabelValues("accepted").Inc()

	t.Run("metrics endpoint exposes collectors", func(t *testing.T) {
		h := NewHandler(m, stubChecker{})
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			`alurjet_executions{status="pending"} 3`,
			`alurjet_ingest_total{result="accepted"} 1`,
			`alurjet_oldest_ready_age_seconds 0`,
			`alurjet_lease_recoveries_total 0`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("metrics output missing %q", want)
			}
		}
	})

	t.Run("healthz healthy returns 200", func(t *testing.T) {
		h := NewHandler(m, stubChecker{})
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"status":"ok"`) {
			t.Fatalf("unexpected body: %s", rec.Body.String())
		}
	})

	t.Run("healthz unhealthy returns 503", func(t *testing.T) {
		h := NewHandler(m, stubChecker{err: domain.ErrDatabaseUnavailable})
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), domain.CodeInternalError) {
			t.Fatalf("unexpected body: %s", rec.Body.String())
		}
	})
}
