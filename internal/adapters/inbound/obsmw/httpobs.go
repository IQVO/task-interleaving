// Package obsmw is the fleet observability middleware stack shared by every
// HTTP binary of this context (ADR 0014 for the api, ADR 0015 for the rest).
// It lives apart from the REST adapter so the read-only agent binaries
// (cmd/mcp, cmd/a2a) can use it without importing the REST adapter.
package obsmw

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/claudioed/task-interleaving/internal/adapters/inbound/requestlog"
)

// isProbe reports the liveness and readiness probes: they fire every few
// seconds per pod, so they are excluded from spans and the RED histogram
// (dashboards and traces stay free of health-check noise).
func isProbe(path string) bool { return path == "/healthz" || path == "/readyz" }

// Use installs the standard on r, in the order the standard fixes, outermost
// first: RequestID, otelchi (the server span, named after the chi route
// pattern, so one span name per route and not per id), the request-duration
// histogram, RequestLogger (it runs inside the span, so its record carries
// trace_id and span_id), then the recoverer. recoverer nil means chi's
// middleware.Recoverer; the REST adapter passes its problem+json one.
//
// telemetry.Setup must have run before the router is built: otelchimetric
// binds the global MeterProvider when it is constructed.
func Use(r *chi.Mux, serviceName string, logger *slog.Logger, recoverer func(http.Handler) http.Handler) {
	if recoverer == nil {
		recoverer = middleware.Recoverer
	}
	r.Use(middleware.RequestID)
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return !isProbe(r.URL.Path) })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if isProbe(req.URL.Path) {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(recoverer)
}
