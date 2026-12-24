package http

import (
	"log/slog"

	"github.com/go-chi/chi/v5"

	"github.com/claudioed/task-interleaving/internal/adapters/inbound/obsmw"
)

// DefaultServiceName names the server spans and HTTP metrics when the
// composition root passes none.
const DefaultServiceName = "task-interleaving"

// useObservability installs the fleet observability middleware (ADR 0014), in
// the order the standard fixes, outermost first: RequestID, otelchi (the server
// span, named after the chi route pattern, so one span name per route and not
// per site id), the request-duration histogram, RequestLogger (it runs inside
// the span, so its record carries trace_id and span_id), then the recoverer (a
// panic is a 500 problem the log still sees).
//
// The stack itself is obsmw.Use, shared with cmd/mcp and cmd/a2a (ADR 0015); the
// REST adapter only contributes its problem+json recoverer.
//
// telemetry.Setup must have run before the router is built: otelchimetric
// binds the global MeterProvider when it is constructed.
func useObservability(r *chi.Mux, serviceName string, logger *slog.Logger) {
	obsmw.Use(r, serviceName, logger, recoverPanic)
}

// orDefault returns name, or fallback when name is empty.
func orDefault(name, fallback string) string {
	if name != "" {
		return name
	}
	return fallback
}
