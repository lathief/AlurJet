package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/lathief/AlurJet/internal/config"
	httpconnector "github.com/lathief/AlurJet/internal/connectors/http"
	"github.com/lathief/AlurJet/internal/controllers"
	"github.com/lathief/AlurJet/internal/engine"
	"github.com/lathief/AlurJet/internal/metrics"
	mysqlrepo "github.com/lathief/AlurJet/internal/repositories/mysql"
	"github.com/lathief/AlurJet/internal/usecases"
	"github.com/lathief/AlurJet/internal/worker"
	"github.com/lathief/AlurJet/migrations"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: alurjet <api|worker|migrate|healthcheck>")
		os.Exit(1)
	}

	var err error
	switch os.Args[1] {
	case "api":
		err = runAPI()
	case "worker":
		err = runWorker()
	case "migrate":
		err = runMigrate()
	case "healthcheck":
		err = runHealthcheck(os.Args[2:])
	default:
		err = fmt.Errorf("unknown subcommand %q (expected: api, worker, migrate, healthcheck)", os.Args[1])
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func newLogger(level slog.Level) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: level,
	}))
}

func runAPI() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	logger := newLogger(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := mysqlrepo.Open(ctx, cfg.MySQL)
	if err != nil {
		return fmt.Errorf("database startup failed: %w", err)
	}
	defer func() { _ = db.Close() }()

	healthRepo := mysqlrepo.NewHealthRepository(db)
	healthUC := usecases.NewHealthUsecase(healthRepo)
	flowRepo := mysqlrepo.NewFlowRepository(db)
	flowUC := usecases.NewFlowUsecase(flowRepo, engine.CompileOptions{
		AllowedOrigins:    cfg.AllowedOrigins,
		DevPrivateOrigin:  cfg.DevPrivateOrigin,
		MaxFlowYAMLBytes:  cfg.MaxFlowYAMLBytes,
		MaxAttemptTimeout: cfg.WorkerAttemptTimeout,
		LookupEnv:         config.LookupFlowVar,
	})
	execRepo := mysqlrepo.NewExecutionRepository(db)
	webhookUC := usecases.NewWebhookUsecase(execRepo, cfg.MaxActivePerFlow)
	executionUC := usecases.NewExecutionUsecase(execRepo, cfg.MaxActivePerFlow)
	m := metrics.New()

	metricsSrv := &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           metrics.NewHandler(m, healthRepo),
		ReadHeaderTimeout: 5 * time.Second,
	}

	maxBody := int(min(max(cfg.MaxPayloadBytes, cfg.MaxFlowYAMLBytes), int64(math.MaxInt)))
	app := controllers.NewServer(controllers.ServerDeps{
		Logger:           logger,
		HealthUC:         healthUC,
		FlowUC:           flowUC,
		WebhookUC:        webhookUC,
		ExecutionUC:      executionUC,
		Metrics:          m,
		AdminAPIKey:      cfg.AdminAPIKey,
		WebhookTokens:    cfg.WebhookTokens,
		MaxBodyBytes:     maxBody,
		MaxFlowYAMLBytes: cfg.MaxFlowYAMLBytes,
		MaxPayloadBytes:  cfg.MaxPayloadBytes,
	})

	errCh := make(chan error, 2)
	go func() {
		logger.Info("metrics server listening", "event", "metrics_started", "addr", cfg.MetricsAddr)
		if serveErr := metricsSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("metrics server: %w", serveErr)
		}
	}()
	go func() {
		logger.Info("api server listening", "event", "api_started", "addr", cfg.HTTPAddr)
		if serveErr := app.Listen(cfg.HTTPAddr); serveErr != nil {
			errCh <- fmt.Errorf("api server: %w", serveErr)
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received", "event", "api_shutdown_started")
	case runErr := <-errCh:
		stop()
		return runErr
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := app.ShutdownWithContext(shutdownCtx); err != nil {
		logger.Error("api shutdown error", "event", "api_shutdown_error", "error", err.Error())
	}
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("metrics shutdown error", "event", "metrics_shutdown_error", "error", err.Error())
	}
	logger.Info("api stopped cleanly", "event", "api_stopped")
	return nil
}

func runWorker() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	logger := newLogger(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := mysqlrepo.Open(ctx, cfg.MySQL)
	if err != nil {
		return fmt.Errorf("database startup failed: %w", err)
	}
	defer func() { _ = db.Close() }()

	healthRepo := mysqlrepo.NewHealthRepository(db)
	if err := healthRepo.CheckHealth(ctx); err != nil {
		return fmt.Errorf("database readiness check failed: %w", err)
	}

	m := metrics.New()
	metricsSrv := &http.Server{
		Addr:              cfg.MetricsAddr,
		Handler:           metrics.NewHandler(m, healthRepo),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("worker metrics server listening", "event", "metrics_started", "addr", cfg.MetricsAddr)
		if serveErr := metricsSrv.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("metrics server: %w", serveErr)
		}
	}()

	execRepo := mysqlrepo.NewExecutionRepository(db)
	outbound := httpconnector.New(httpconnector.Options{
		AllowedOrigins:         cfg.AllowedOrigins,
		DevPrivateOrigin:       cfg.DevPrivateOrigin,
		MaxOutboundBytes:       cfg.MaxOutboundBytes,
		MaxResponseHeaderBytes: cfg.MaxResponseHeaderBytes,
		LookupEnv:              config.LookupFlowVar,
	})
	processor := usecases.NewExecutionProcessor(execRepo, outbound, cfg.WorkerAttemptTimeout, nil)

	runner := worker.NewRunner(worker.Options{
		Logger:           logger,
		Repo:             execRepo,
		Processor:        processor,
		Metrics:          m,
		PollInterval:     cfg.WorkerPollInterval,
		LeaseDuration:    cfg.WorkerLeaseDuration,
		Concurrency:      cfg.WorkerConcurrency,
		RecoveryInterval: cfg.WorkerRecoveryInterval,
		RecoveryBatch:    cfg.WorkerRecoveryBatch,
		RetentionDays:    cfg.RetentionDays,
	})
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- runner.Run(ctx)
	}()

	select {
	case <-ctx.Done():
		logger.Info("worker shutdown signal received", "event", "worker_shutdown_started")
	case srvErr := <-errCh:
		stop()
		return srvErr
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	select {
	case runErr := <-doneCh:
		if runErr != nil {
			logger.Error("worker loop exited with error", "event", "worker_error", "error", runErr.Error())
		}
	case <-shutdownCtx.Done():
		logger.Error("worker shutdown timed out", "event", "worker_shutdown_timeout")
	}

	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("metrics shutdown error", "event", "metrics_shutdown_error", "error", err.Error())
	}
	logger.Info("worker stopped cleanly", "event", "worker_stopped")
	return nil
}

func runMigrate() error {
	cfg, err := config.LoadMySQL()
	if err != nil {
		return fmt.Errorf("invalid mysql configuration: %w", err)
	}
	logger := newLogger(slog.LevelInfo)
	logger.Info("starting database migration",
		"event", "migrate_started",
		"host", cfg.Host,
		"port", cfg.Port,
		"database", cfg.Database,
	)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := mysqlrepo.RunMigrations(ctx, cfg, migrations.FS); err != nil {
		return err
	}
	logger.Info("database migration completed", "event", "migrate_completed")
	return nil
}

func runHealthcheck(args []string) error {
	targetURL := ""
	if len(args) > 0 && strings.TrimSpace(args[0]) != "" {
		targetURL = strings.TrimSpace(args[0])
	} else {
		addr := strings.TrimSpace(os.Getenv("ALURJET_METRICS_ADDR"))
		if addr == "" {
			addr = ":9090"
		}
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			port = strings.TrimPrefix(addr, ":")
		}
		targetURL = "http://127.0.0.1:" + port + "/healthz"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return fmt.Errorf("build healthcheck request: %w", err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req) // #nosec G107 -- targetURL is local healthcheck endpoint from operator CLI/env
	if err != nil {
		return fmt.Errorf("healthcheck request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned status %d", resp.StatusCode)
	}
	return nil
}
