# ADR 0016: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends [ADR 0014](/docs/adr/0014-adopt-the-fleet-observability-standard) and [ADR 0015](/docs/adr/0015-telemetry-setup-on-every-binary). It changes no API contract, event payload, schema, migration, auth or domain code.

## Context

ADR 0015 put `telemetry.Setup` on every binary. Still missing: database spans, producer spans, MCP tool spans and `/readyz` exclusion. Error texts that repeat payload or row content also reached logs and spans, and the A2A span name carried a client-chosen skill id.

## Decision

- Every pgxpool is opened by `outbound/pgtrace`: otelpgx spans without bound values, pool stats, and every span error reduced to severity and SQLSTATE (or a fixed text).
- The outbox relay starts one producer span per message, a child of the trace stored in the row; dead-letter publishes start one under the failed consume span. Both replace the message's `traceparent`.
- Every MCP `tools/call` has one `mcp.tool <name>` span and every A2A request one `a2a.skill <id>` span. Unadvertised names are `unknown`; no client text is a span status.
- Log and span error texts go through `application/errdesc` (PostgreSQL errors become their SQLSTATE). Consumer decode errors name only the field and JSON kind, and an invalid envelope only its class. `x-dlq-error` keeps the full store cause.
- `/readyz`, like `/healthz`, has no span and no RED sample.
- The consume loop's error lines carry the failed attempt's `trace_id`.
- A fitness test fails on a JSON log handler without trace ids and on a pgxpool opened outside `pgtrace`.

## Consequences

- A relayed message's `traceparent` names the publish span, not the writing request's span; the trace id is the same. A row stored without a context starts a new trace once a propagator is installed.
- PostgreSQL error messages are no longer in logs or spans; use the SQLSTATE and, for dead letters, the `x-dlq-error` header.
