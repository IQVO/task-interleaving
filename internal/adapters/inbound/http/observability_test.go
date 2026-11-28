package http_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	inboundhttp "github.com/claudioed/task-interleaving/internal/adapters/inbound/http"
	"github.com/claudioed/task-interleaving/internal/adapters/outbound/memory"
	"github.com/claudioed/task-interleaving/internal/application/usecases"
)

// useReader installs a ManualReader-backed global MeterProvider for the test.
// otelchimetric binds the global provider when the router is BUILT, so call
// this before building the router.
func useReader(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })
	return reader
}

// durationRoutes returns the http.route values of the data points of the
// http.server.request.duration histogram (and whether the histogram exists).
func durationRoutes(t *testing.T, reader sdkmetric.Reader) (routes map[string]bool, found bool) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	routes = map[string]bool{}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "http.server.request.duration" {
				continue
			}
			found = true
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("http.server.request.duration is a %T, want a float64 Histogram", m.Data)
			}
			for _, dp := range hist.DataPoints {
				route, _ := dp.Attributes.Value(attribute.Key("http.route"))
				routes[route.AsString()] = true
			}
		}
	}
	return routes, found
}

// observabilityRouter is the REST router over the in-memory policy repository.
func observabilityRouter(logger *slog.Logger) http.Handler {
	return inboundhttp.NewRouter(&inboundhttp.Server{
		GetPolicy: &usecases.GetPolicy{Policies: memory.NewPolicyRepo()},
		Logger:    logger,
	})
}

// TestRouterEmitsTheRequestDurationHistogramLabelledByRoutePattern proves the
// Tier 1 HTTP RED metric of ADR 0014: http.server.request.duration exists and
// carries the chi route pattern as http.route, so a site id in the path never
// becomes a label.
func TestRouterEmitsTheRequestDurationHistogramLabelledByRoutePattern(t *testing.T) {
	reader := useReader(t)
	router := observabilityRouter(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sites/SITE-1/policy", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an unknown policy", rec.Code)
	}

	routes, found := durationRoutes(t, reader)
	if !found {
		t.Fatal("http.server.request.duration was not emitted: the router lacks otelchimetric")
	}
	if !routes["/sites/{siteId}/policy"] {
		t.Errorf("routes = %v, want the chi pattern /sites/{siteId}/policy", routes)
	}
	for route := range routes {
		if strings.Contains(route, "SITE-1") {
			t.Errorf("route label %q carries a raw id: the series would explode in cardinality", route)
		}
	}
}
