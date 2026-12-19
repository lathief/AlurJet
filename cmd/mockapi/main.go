package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

const maxReceivedHistory = 1000

type receivedRequest struct {
	Method               string          `json:"method"`
	Path                 string          `json:"path"`
	IdempotencyKey       string          `json:"idempotency_key"`
	AuthorizationPresent bool            `json:"authorization_present"`
	Status               int             `json:"status"`
	Body                 json.RawMessage `json:"body"`
}

type mockReceiver struct {
	mu       sync.Mutex
	mode     string
	seenKeys map[string]int
	received []receivedRequest
}

func newMockReceiver(mode string) *mockReceiver {
	if mode == "" {
		mode = "success"
	}
	return &mockReceiver{
		mode:     mode,
		seenKeys: make(map[string]int),
		received: make([]receivedRequest, 0),
	}
}

func (m *mockReceiver) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	mux.HandleFunc("/orders", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		key := r.Header.Get("Idempotency-Key")
		hasAuth := strings.TrimSpace(r.Header.Get("Authorization")) != ""

		m.mu.Lock()
		status := m.decideStatusLocked(key)
		recBody := json.RawMessage("null")
		if json.Valid(rawBody) {
			recBody = append(json.RawMessage(nil), rawBody...)
		}
		if len(m.received) >= maxReceivedHistory {
			m.received = m.received[1:]
		}
		m.received = append(m.received, receivedRequest{
			Method:               r.Method,
			Path:                 r.URL.Path,
			IdempotencyKey:       key,
			AuthorizationPresent: hasAuth,
			Status:               status,
			Body:                 recBody,
		})
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status >= 500 {
			_, _ = w.Write([]byte(`{"error":"simulated target failure"}`))
			return
		}
		_, _ = w.Write([]byte(`{"status":"received"}`))
	})

	mux.HandleFunc("/_received", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		m.mu.Lock()
		snapshot := append([]receivedRequest(nil), m.received...)
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": snapshot})
	})

	return mux
}

func (m *mockReceiver) decideStatusLocked(idempotencyKey string) int {
	switch m.mode {
	case "always_fail":
		return http.StatusInternalServerError
	case "fail_once":
		k := idempotencyKey
		if k == "" {
			k = "_empty"
		}
		m.seenKeys[k]++
		if m.seenKeys[k] == 1 {
			return http.StatusInternalServerError
		}
		return http.StatusOK
	default:
		return http.StatusOK
	}
}

func main() {
	port := strings.TrimSpace(os.Getenv("ALURJET_MOCK_PORT"))
	if port == "" {
		port = "8081"
	}

	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		hcCtx, hcCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer hcCancel()
		req, err := http.NewRequestWithContext(hcCtx, http.MethodGet, "http://127.0.0.1:"+port+"/healthz", nil)
		if err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck request failed: %v\n", err)
			os.Exit(1)
		}
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Do(req) // #nosec G107 -- loopback healthcheck URL from ALURJET_MOCK_PORT
		if err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			os.Exit(1)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			fmt.Fprintf(os.Stderr, "healthcheck status: %d\n", resp.StatusCode)
			os.Exit(1)
		}
		return
	}

	mode := strings.TrimSpace(os.Getenv("ALURJET_MOCK_MODE"))
	if mode == "" {
		mode = "success"
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	rec := newMockReceiver(mode)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           rec.handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("mock receiver listening", "event", "mock_started", "port", port, "mode", mode)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		logger.Error("mock server failed", "event", "mock_error", "error", err.Error())
		os.Exit(1)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}
