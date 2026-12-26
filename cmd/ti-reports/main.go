// Command ti-reports is the read-only HTTP reader of the task-interleaving
// analytics read side (ADR 0008): GET /reports/hint-adoption,
// GET /reports/freshness and /healthz on :8092, answered from the ANALYTICAL
// database only (a read-only pool; the database role should be read-only too).
// It writes nothing and never opens the OLTP database or Kafka, and calls no
// sibling context. No auth layer: access control is the in-cluster boundary
// (fleet rule).
//
// Environment:
//
//	ANALYTICS_DATABASE_URL  analytical Postgres DSN, ideally a read-only role (required)
//	HTTP_ADDR               listen address (default :8092)
//	LOG_LEVEL               debug | info | warn (or warning) | error (default info)
//	OTEL_EXPORTER_OTLP_ENDPOINT  Collector OTLP/gRPC endpoint (default localhost:4317); OTEL_SERVICE_NAME, SERVICE_VERSION and
//	                          ENVIRONMENT complete the telemetry contract (ADR 0015, cmd/ti-reports/telemetry.go)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/claudioed/task-interleaving/internal/application/errdesc"

	inboundhttp "github.com/claudioed/task-interleaving/internal/adapters/inbound/http"
	"github.com/claudioed/task-interleaving/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/task-interleaving/internal/bootretry"
	"github.com/claudioed/task-interleaving/internal/telemetry"
)

const shutdownTimeout = 10 * time.Second

var errMissingAnalyticsURL = errors.New("ANALYTICS_DATABASE_URL is required: the reports are served from the analytical database")

func main() {
	if err := run(); err != nil {
		slog.Error("ti-reports exited with error", "error", errdesc.Describe(err))
		os.Exit(1)
	}
}

func run() error {
	logger := newLogger(getenv("LOG_LEVEL", "info"))
	slog.SetDefault(logger)

	url := os.Getenv("ANALYTICS_DATABASE_URL")
	if url == "" {
		return errMissingAnalyticsURL
	}

	// Telemetry starts after the configuration check (a configuration error
	// must still fail fast, never wait on a telemetry flush) and before the
	// router is built: otelchimetric binds the global MeterProvider when the
	// router is constructed (ADR 0015). Deferred FIRST so it runs LAST.
	telemetryCfg := loadTelemetryEnv(os.Getenv)
	flushTelemetry, err := startTelemetry(logger, telemetryCfg)
	if err != nil {
		return err
	}
	defer flushTelemetry()

	ctx := context.Background()
	pool, err := analyticsstore.NewReadOnlyPool(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	// Retried: the first outbound dial of an injected pod can be reset (Istio
	// native sidecars).
	if err := bootretry.Retry(ctx, logger, "ping analytics database", func() error { return pool.Ping(ctx) }); err != nil {
		return err
	}

	httpAddr := getenv("HTTP_ADDR", ":8092")
	srv := &http.Server{
		Addr:              httpAddr,
		Handler:           inboundhttp.NewReportsRouter(&inboundhttp.ReportsServer{Reader: analyticsstore.NewReader(pool), Logger: logger, ServiceName: telemetryCfg.serviceName}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErr := make(chan error, 1)
	go func() {
		logger.Info("reports server listening", "addr", httpAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()

	sig, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serveErr:
		return fmt.Errorf("reports server failed: %w", err)
	case <-sig.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl})))
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
