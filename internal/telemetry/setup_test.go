package telemetry

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
)

// TestSetupKeepsThePrometheusExposition is the additive proof of ADR 0014:
// the MeterProvider telemetry.Setup installs carries the Prometheus reader
// next to the OTLP reader, so the taskinterleaving_* instruments -- built at
// var-init from the global meter, BEFORE any provider is set -- still show up
// in the exposition format served on GET /metrics, exactly as they did when
// PrometheusMetrics was the only provider.
func TestSetupKeepsThePrometheusExposition(t *testing.T) {
	previous := otel.GetMeterProvider()
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	flush, metrics, err := Setup(context.Background(), "task-interleaving", "test", "localhost:4317")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer flush(context.Background())

	HintIssued(context.Background(), "SITE-1")
	ObserveRecommender(2 * time.Millisecond)

	if metrics == nil {
		t.Fatal("Setup returned no GET /metrics handler")
	}
	rec := httptest.NewRecorder()
	metrics.ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		"taskinterleaving_hints_issued",
		"taskinterleaving_recommender_duration",
		`site="SITE-1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the exposition format lacks %q", want)
		}
	}
}

// TestSetupDefaults pins the fallbacks behind the env contract.
func TestSetupDefaults(t *testing.T) {
	if DefaultEndpoint != "localhost:4317" {
		t.Errorf("DefaultEndpoint = %q", DefaultEndpoint)
	}
	if DefaultServiceVersion != "dev" {
		t.Errorf("DefaultServiceVersion = %q", DefaultServiceVersion)
	}
	if DefaultEnvironment != "local" {
		t.Errorf("DefaultEnvironment = %q", DefaultEnvironment)
	}
}

// TestNormalizeEndpoint covers the forms the endpoint accepts: empty, bare
// host:port (prefixed with http://), and a full URL (passed through).
func TestNormalizeEndpoint(t *testing.T) {
	cases := map[string]string{
		"":                        "http://localhost:4317",
		"otel-collector:4317":     "http://otel-collector:4317",
		"http://collector:4317":   "http://collector:4317",
		"https://collector:4317":  "https://collector:4317",
		"collector.svc:4317/path": "http://collector.svc:4317/path",
	}
	for raw, want := range cases {
		t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", raw)
		if got := normalizeEndpoint(raw); got != want {
			t.Errorf("normalizeEndpoint(%q) = %q, want %q", raw, got, want)
		}
	}
}

// TestNormalizeEndpointRewritesTheEnvVar pins the side effect: the exporters
// read OTEL_EXPORTER_OTLP_ENDPOINT themselves before any explicit option, and
// a scheme-less value would log a parse ERROR at every startup; the bare form
// is rewritten in place.
func TestNormalizeEndpointRewritesTheEnvVar(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "collector:4317")
	if got := normalizeEndpoint("collector:4317"); got != "http://collector:4317" {
		t.Fatalf("normalizeEndpoint = %q", got)
	}
	if v := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); v != "http://collector:4317" {
		t.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT = %q, want the normalized form", v)
	}
}
