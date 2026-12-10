package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/lathief/AlurJet/internal/domain"
)

// Metrics holds Prometheus collectors exposed by API and worker (ADR-009, no slug label).
type Metrics struct {
	Registry               *prometheus.Registry
	Executions             *prometheus.GaugeVec
	OldestReadyAgeSeconds  prometheus.Gauge
	AttemptsTotal          *prometheus.CounterVec
	AttemptDurationSeconds prometheus.Histogram
	IngestTotal            *prometheus.CounterVec
	LeaseRecoveriesTotal   prometheus.Counter
}

// New constructs and registers all AlurJet Prometheus collectors on a dedicated registry.
func New() *Metrics {
	reg := prometheus.NewRegistry()

	m := &Metrics{
		Registry: reg,
		Executions: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "alurjet_executions",
			Help: "Current number of executions by status (including derived retry_scheduled).",
		}, []string{"status"}),
		OldestReadyAgeSeconds: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "alurjet_oldest_ready_age_seconds",
			Help: "Age in seconds of the oldest ready pending execution.",
		}),
		AttemptsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alurjet_attempts_total",
			Help: "Total number of execution attempts by outcome.",
		}, []string{"outcome"}),
		AttemptDurationSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "alurjet_attempt_duration_seconds",
			Help:    "Duration in seconds of outbound execution attempts.",
			Buckets: prometheus.DefBuckets,
		}),
		IngestTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "alurjet_ingest_total",
			Help: "Total webhook ingest requests by result.",
		}, []string{"result"}),
		LeaseRecoveriesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "alurjet_lease_recoveries_total",
			Help: "Total number of expired execution leases recovered.",
		}),
	}

	reg.MustRegister(
		m.Executions,
		m.OldestReadyAgeSeconds,
		m.AttemptsTotal,
		m.AttemptDurationSeconds,
		m.IngestTotal,
		m.LeaseRecoveriesTotal,
	)

	return m
}

// NewHandler serves /metrics and /healthz on ALURJET_METRICS_ADDR.
func NewHandler(m *Metrics, checker domain.HealthChecker) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")
		if err := checker.CheckHealth(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"code":    domain.CodeInternalError,
					"message": "database unavailable",
				},
			})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	return mux
}
