package main

import (
	"testing"

	"github.com/claudioed/task-interleaving/internal/telemetry"
)

func TestLoadTelemetryEnvDefaults(t *testing.T) {
	got := loadTelemetryEnv(func(string) string { return "" })
	if got.serviceName != "task-interleaving" {
		t.Errorf("serviceName = %q, want task-interleaving", got.serviceName)
	}
	if got.serviceVersion != telemetry.DefaultServiceVersion {
		t.Errorf("serviceVersion = %q, want %q", got.serviceVersion, telemetry.DefaultServiceVersion)
	}
	if got.otlpEndpoint != telemetry.DefaultEndpoint {
		t.Errorf("otlpEndpoint = %q, want %q", got.otlpEndpoint, telemetry.DefaultEndpoint)
	}
}

func TestLoadTelemetryEnvOverrides(t *testing.T) {
	env := map[string]string{
		"OTEL_SERVICE_NAME":           "custom",
		"SERVICE_VERSION":             "1.2.3",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://collector:4317",
	}
	got := loadTelemetryEnv(func(k string) string { return env[k] })
	if got.serviceName != "custom" || got.serviceVersion != "1.2.3" || got.otlpEndpoint != "http://collector:4317" {
		t.Errorf("overrides not honoured: %+v", got)
	}
}

// TestStartTelemetryFlushesWithoutCollector is the boot test of ADR 0014:
// startTelemetry must come up and flush cleanly with no Collector listening
// (export is non-blocking, the flush is bounded). The taskinterleaving_* series
// staying on GET /metrics is proved in internal/telemetry's own test, in a
// process that calls Setup exactly once; this package's integration tests boot
// run() first, and Setup is once-per-process by contract (the Prometheus
// exporter registers on the default registry).
func TestStartTelemetryFlushesWithoutCollector(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "true")
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	t.Setenv("OTEL_METRICS_EXPORTER", "none")
	flush, _, err := startTelemetry(newLogger("error"), loadTelemetryEnv(func(string) string { return "" }))
	if err != nil {
		t.Fatalf("startTelemetry: %v", err)
	}
	flush()
}
