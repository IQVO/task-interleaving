package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	inbounda2a "github.com/claudioed/task-interleaving/internal/adapters/inbound/a2a"
)

// observe installs in-memory providers, builds the router with build and
// serves GET /healthz and GET probe. It returns the finished span names and
// the http.route values of http.server.request.duration.
func observe(t *testing.T, probe string, build func() http.Handler) (spans, routes []string) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	recorder := tracetest.NewSpanRecorder()
	prevM, prevT := otel.GetMeterProvider(), otel.GetTracerProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetMeterProvider(prevM); otel.SetTracerProvider(prevT) })

	h := build()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, probe, nil))

	for _, s := range recorder.Ended() {
		spans = append(spans, s.Name())
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if m.Name != "http.server.request.duration" || !ok {
				continue
			}
			for _, dp := range hist.DataPoints {
				route, _ := dp.Attributes.Value("http.route")
				routes = append(routes, route.AsString())
			}
		}
	}
	return spans, routes
}

// TestRouterEmitsSpansAndRequestDuration proves ADR 0015 for this binary: a
// real route yields one server span and one http.server.request.duration
// point, and the liveness probe yields neither.
func TestRouterEmitsSpansAndRequestDuration(t *testing.T) {
	spans, routes := observe(t, "/.well-known/agent-card.json", func() http.Handler {
		card := inbounda2a.Card(inbounda2a.Config{AgentURL: testAgentURL, Version: "test"})
		return newRouter(inbounda2a.Handler(inbounda2a.NewExecutor(inbounda2a.Deps{})), card, "task-interleaving-a2a", quietLogger())
	})
	if len(spans) != 1 {
		t.Errorf("spans = %v, want exactly one (the probe must stay out of traces)", spans)
	}
	if len(routes) != 1 || routes[0] == "" {
		t.Errorf("http.server.request.duration routes = %v, want one non-empty http.route", routes)
	}
}
