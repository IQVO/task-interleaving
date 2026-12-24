# ADR 0014: Adopt the fleet observability standard

## Status

Accepted (2026-11-28). Brings `cmd/api` to the fleet observability standard (inventory-storage ADR 0016, wes-work-planning ADR 0013, pick-face-replenishment ADR 0013) and closes the task-interleaving row of the fleet ecosystem-gaps tracker that says `cmd/api` emits metrics but no traces, no OTLP export and no trace-correlated logs. It changes no API contract, no event payload, no schema and no domain code.

## Context

Until this ADR the service had structured logs, five business instruments on `GET /metrics` (the OTel Prometheus exporter, ADR 0008-adjacent dashboards scraping the `taskinterleaving_*` series) and nothing else: no `telemetry.Setup`, no OTLP export, no HTTP request metrics, no server spans, logs without a trace id. The Kong chart plugin already sends OTLP traces for Kong-routed HTTP, so a request could be followed into the gateway but not into this service: the chain stopped at the pod boundary.

## Decision

The service adopts Tier 1 of the standard, ADDITIVELY to the existing Prometheus exposition. Reference implementation copied in this order: pick-face-replenishment's ADR 0013 / `cmd/api/telemetry.go` (closest sibling, same age, same standard), then inventory-storage's telemetry package (canonical `Setup` / `slogotel.go` source).

### Tier 1: what flows now from the api pod

1. **`telemetry.Setup`** (`internal/telemetry/setup.go`): OTLP/gRPC trace and metric exporters, W3C trace-context propagator, Go runtime metrics, `service.name`, `service.version` and `deployment.environment.name` (from `ENVIRONMENT`). An empty endpoint falls back to `DefaultEndpoint` (`localhost:4317`); export is lazy and non-blocking, so a missing Collector costs telemetry and never availability.
2. **`cmd/api/telemetry.go`**: `loadTelemetryEnv` reads `OTEL_SERVICE_NAME` (default `task-interleaving`), `OTEL_EXPORTER_OTLP_ENDPOINT` and `SERVICE_VERSION` (`ENVIRONMENT` is read by `Setup`). `startTelemetry` runs after the configuration check (a configuration error must still fail fast) and defers the flush (5 s bound) so it runs after the server and the workers have stopped. The JSON logger is wrapped in `telemetry.WithTraceContext` (`internal/telemetry/slogotel.go`), which adds `trace_id` and `span_id` to any record logged with a span in its context.
3. **HTTP middleware** on the REST router, in the order the standard fixes:
   `RequestID` -> `otelchi.Middleware` -> `otelchimetric.NewServerRequestDuration` -> `RequestLogger` -> `Recoverer`
   (`internal/adapters/inbound/http/observability.go`; the request logger lives in `internal/adapters/inbound/requestlog`, copied from pick-face-replenishment). The span is named after the chi route pattern and `http.server.request.duration` carries `http.route` as that pattern, so a site id in the path never becomes a label. `otelchi` wraps every route including `/metrics` and the probes (the request logger itself skips `/healthz` and `/readyz`); `/healthz` is unchanged.

### Why BOTH the OTLP export and the Prometheus exposition (the deviation)

The fleet standard installs one MeterProvider with one OTLP reader. This repo already had a working Prometheus exposition on `GET /metrics` whose `taskinterleaving_*` series the warehouse-infra context dashboard queries, and the constraint of this change is additive-only. `Setup` therefore installs ONE MeterProvider carrying TWO readers: the standard's OTLP/gRPC PeriodicReader (traces and metrics to the Collector) and the existing Prometheus reader (prometheus.go). Every instrument reaches both; the returned `http.Handler` is what `cmd/api` mounts on `GET /metrics`, exactly what `PrometheusMetrics()` returned before (that function is kept, unchanged, and still covers its own test). `Setup` registers the Prometheus exporter on the default registry, so like `PrometheusMetrics` it is called at most once per process.

### Trace propagation across Kafka: no code needed, and where it stops

The outbox repository already injects the W3C trace context of the writing request into every row's `headers`. Before this ADR nothing installed a propagator, so the headers were empty; `telemetry.Setup` installs one, which makes that code live with no change and no migration: a hint issued over HTTP now carries the Kong trace onto the Kafka message. Limit: the span only exists for a write that arrives over HTTP. The Kafka consumers do not extract a trace context from the incoming message, so rows raised by an event-driven evaluation carry no `traceparent` — the same limit pick-face-replenishment's ADR 0013 reports. Reported, not fixed here.

### Chart

`otel.enabled`, `otel.endpoint`, `otel.serviceName`, `otel.serviceVersion` (empty falls back to `image.tag`, then the chart `appVersion`) and a top-level `environment`. While `otel.enabled`, the api Deployment renders `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SERVICE_NAME`, `SERVICE_VERSION` and `ENVIRONMENT`, and every `extraEnv` list refuses those chart-owned names (`task-interleaving.otelEnv` / `requireNoOtelEnv`). The variables are rendered into the Deployment env only, not the api ConfigMap: TI's ConfigMap invariant requires every key to be a variable `cmd/api` itself reads, and `ENVIRONMENT` is read by `internal/telemetry`. The render test carries the constant list of the four.

### Scope

`cmd/api` only. `cmd/mcp`, `cmd/a2a`, `cmd/ti-projector` and `cmd/ti-reports` do not call `telemetry.Setup`: the a2a adapter's per-skill spans still record nothing in their own processes (the global tracer stays a no-op there), and `cmd/mcp` and the analytics binaries expose no `/metrics`. Their chart env-contract comments already name `SERVICE_VERSION` / `ENVIRONMENT` / `OTEL_EXPORTER_OTLP_ENDPOINT` without rendering them — stale comments, reported.

## Consequences

- A request to the REST router produces a server span named after the route pattern and `http.server.request.duration` (`http_server_request_duration_seconds`) with `http.route` (proved by `internal/adapters/inbound/http/observability_test.go` with an in-memory `ManualReader`); logs inside the span carry `trace_id`/`span_id`.
- The Prometheus exposition is unchanged: the same `taskinterleaving_*` series and the client's default collectors; the OTel Go runtime instruments additionally appear on it and on the Collector (additive).
- New deps: `riandyrn/otelchi` v0.12.3, `otlptracegrpc`/`otlpmetricgrpc` v1.47.0, `contrib/instrumentation/runtime` v0.72.0; `golang.org/x/net` moves to v0.62.0 and `make vuln` runs clean on the final tree (the only finding, GO-2026-5932 in `x/crypto/openpgp`, pre-exists and is not called).
- The only new test-environment obligation: integration tests that boot `run()` set `OTEL_SDK_DISABLED=true` so shutdown does not wait for a final flush to a Collector that is not there.
- `warehouse-infra` and its dashboards are not touched by this change; a follow-up values PR can point `otel.endpoint` at the in-cluster Collector (already the chart default).
