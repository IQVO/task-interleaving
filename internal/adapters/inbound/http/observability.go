package http

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/claudioed/task-interleaving/internal/adapters/inbound/requestlog"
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
// telemetry.Setup must have run before the router is built: otelchimetric
// binds the global MeterProvider when it is constructed.
func useObservability(r *chi.Mux, serviceName string, logger *slog.Logger) {
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(recoverPanic)
}

// UseObservability is useObservability for the sibling binaries' routers
// (cmd/mcp, cmd/a2a; ADR 0015): the same middleware, in the same order, so
// every HTTP binary of this context traces and measures requests alike.
func UseObservability(r *chi.Mux, serviceName string, logger *slog.Logger) {
	useObservability(r, serviceName, logger)
}

// orDefault returns name, or fallback when name is empty.
func orDefault(name, fallback string) string {
	if name != "" {
		return name
	}
	return fallback
}
