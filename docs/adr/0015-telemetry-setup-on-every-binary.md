# ADR 0015: Telemetry.Setup on every binary

## Status

Accepted (2026-12-12). Extends [ADR 0014](/docs/adr/0014-adopt-the-fleet-observability-standard), which adopted the fleet observability standard on `cmd/api` only, to `cmd/mcp`, `cmd/a2a`, `cmd/ti-projector` and `cmd/ti-reports`, and closes the task-interleaving row of the ecosystem-gaps tracker (row 54). It changes no API contract, no event payload, no schema, no auth and no domain code; ADR 0014's body is unchanged.

## Context

ADR 0014 left the other four binaries on no-op global providers: the A2A adapter's per-skill spans recorded nothing in their own process, the MCP and reports pods had no request metrics, and the projector's consumption was invisible to a trace. The chart's env-contract comments on the mcp and projector Deployments named `SERVICE_VERSION`, `ENVIRONMENT` and `OTEL_EXPORTER_OTLP_ENDPOINT` while no rendered entry set them. The Kafka consumers did not read the `traceparent` that the outbox repository already stores on every row.

## Decision

### Every binary runs `telemetry.Setup`

Each of `cmd/mcp`, `cmd/a2a`, `cmd/ti-projector` and `cmd/ti-reports` has a `telemetry.go` copied from `cmd/api` (reference: pick-face-replenishment's per-binary files, ADR 0013): `loadTelemetryEnv` reads `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT` and `SERVICE_VERSION` (`ENVIRONMENT` is read by `Setup`), `startTelemetry` calls `telemetry.Setup`, logs `telemetry configured` and returns the flush func, which is deferred first so it runs last, bounded to 5 s. It starts after the configuration check, so a missing `DATABASE_URL` or `A2A_AGENT_URL` still fails fast without waiting on a flush, and before the router is built (`otelchimetric` binds the global MeterProvider at construction). Default `OTEL_SERVICE_NAME`s: `task-interleaving-mcp`, `-a2a`, `-projector`, `-reports`; the api keeps `task-interleaving`. The JSON logger of every binary is wrapped in `telemetry.WithTraceContext`.

`Setup` is unchanged, so the Prometheus reader still exists in each process, but only `cmd/api` mounts the returned handler on `GET /metrics`: the other binaries gain no endpoint, and the `taskinterleaving_*` instruments and their names are untouched (only the api registers them).

### HTTP middleware, one stack for all

The stack moved from the REST adapter into `internal/adapters/inbound/obsmw` (`obsmw.Use`), in the order the standard fixes, outermost first: `RequestID` -> `otelchi.Middleware` -> `otelchimetric.NewServerRequestDuration` -> `RequestLogger` -> recoverer. `/healthz` is excluded from the span and the histogram. The REST adapter calls it with its problem+json recoverer, so the api is behaviourally unchanged; `cmd/mcp` and `cmd/a2a` call it with chi's `Recoverer`, and `cmd/ti-reports` gets it through `NewReportsRouter` (which previously had only the recoverer). The package is separate from `internal/adapters/inbound/http` because `TestAgentSurfacesAreReadOnly` forbids the agent binaries from importing the REST adapter. The A2A per-skill spans now record in the a2a process. The projector's only HTTP surface is its `/healthz` and `/readyz` admin mux, which is deliberately not traced (probe noise): it gets Setup, runtime metrics and consume spans, no HTTP middleware (as pick-face-replenishment's projector).

### Kafka trace-context extraction: done

inventory-storage already extracts it with a reusable pattern (a `headerCarrier` over the kafka-go headers, `otel.GetTextMapPropagator().Extract`, a `kafka.consume <topic>` consumer span). It is applied here in `internal/adapters/inbound/kafka/tracing.go`: `traced` wraps the handle func of both run loops (the fulfillment/layout `Consumer` and the `AnalyticsConsumer`), so every handling attempt, retries included, runs inside a span that is a child of the producer's span, and the handler's context carries it. The handler's error is returned untouched and recorded on the span, so retry, dead-letter and commit behaviour is unchanged; a message with no `traceparent` starts a root span. Because the outbox repository injects `traceparent` from the context it is given, a row inserted by a use case that runs in a consume span carries that trace onto the next message by construction; no end-to-end test covers that second hop. pick-face-replenishment's ADR 0013 still records the extraction as a known limit; this ADR does not.

### Chart

While `otel.enabled`, EVERY component Deployment (api, mcp, a2a, projector, reports; the colocated agents pod inherits mcp and a2a) renders `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_SERVICE_NAME`, `SERVICE_VERSION` and `ENVIRONMENT` through `task-interleaving.otelEnv`, and each component's `extraEnv` refuses those names (`requireNoOtelEnv`). Off the api, `OTEL_SERVICE_NAME` is `<otel.serviceName>-<component>`, the same default each binary falls back to. The variables stay in the Deployment env, not the api ConfigMap, for ADR 0014's reason (every ConfigMap key must be read by `cmd/api`, and the other components never mount it). No new values key. `charts/task-interleaving/tests/render_test.sh` asserts the four variables, the service names, the refusals and the agents pod; the docs env table is `docs/docs/operations/configuration.md`.

## Consequences

- Traces and metrics reach the Collector from all five pods; the HTTP binaries emit `http.server.request.duration` with `http.route`; the consumers emit `kafka.consume` spans linked to the producer's.
- The one new package is `obsmw`; `useObservability` in the REST adapter is now a one-line call into it.
- A Collector that is down still costs only telemetry. Tests that boot a `run()` set `OTEL_SDK_DISABLED=true`, as in ADR 0014.
- Not done, reported: the mcp, a2a, projector and reports pods expose no `/metrics` (no Prometheus scrape of them); the Grafana context dashboard still has no panel on any of these signals; `warehouse-infra` is not touched.
