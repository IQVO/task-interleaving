package main

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	inboundhttp "github.com/claudioed/task-interleaving/internal/adapters/inbound/http"
)

// newRouter wraps the MCP handler in a small chi router so the binary is
// deployable behind Kubernetes probes:
//
//   - GET /healthz  -> 200 {"status":"ok"} (open; liveness/readiness probes).
//   - /  and /mcp   -> the MCP Streamable HTTP handler. Both paths are served
//     so warehouse-ops-agent's *_MCP_ENDPOINT convention (".../mcp") and a
//     root-mounted endpoint both work.
//
// The fleet observability middleware (ADR 0015) wraps every route; /healthz
// is excluded from spans and the duration histogram.
//
// No auth middleware is ever added here (TestNoAuthMiddlewareReintroduced).
func newRouter(mcpHandler http.Handler, serviceName string, logger *slog.Logger) http.Handler {
	r := chi.NewRouter()
	inboundhttp.UseObservability(r, serviceName, logger)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Mount("/mcp", mcpHandler)
	r.Mount("/", mcpHandler)
	return r
}
