package obsmw_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/task-interleaving/internal/adapters/inbound/obsmw"
)

func TestProbesHaveNoSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })
	r := chi.NewRouter()
	obsmw.Use(r, "svc", slog.New(slog.DiscardHandler), nil)
	for _, p := range []string{"/healthz", "/readyz", "/work"} {
		r.Get(p, func(http.ResponseWriter, *http.Request) {})
	}
	for _, p := range []string{"/healthz", "/readyz", "/work"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	if spans := recorder.Ended(); len(spans) != 1 {
		t.Fatalf("got %d spans, want only /work: %v", len(spans), spans)
	}
}
