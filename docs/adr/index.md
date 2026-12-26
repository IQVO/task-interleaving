---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
---

# Architecture decision records

The decisions of `task-interleaving`, in the order they were taken. The ADR
bodies are immutable; a changed decision gets a new ADR that supersedes the old
one. The *Status* column is copied from each ADR's own `## Status` section.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](/docs/adr/0001-task-interleaving-bounded-context) | task-interleaving as the advisor of next-task hints at a station | Accepted (2026-10-17) |
| [0002](/docs/adr/0002-stationtrip-and-policy-aggregates) | the StationTrip and InterleavingPolicy aggregates, the recommender and the policy ports | Accepted (2026-10-17) |
| [0003](/docs/adr/0003-local-copies-and-consumed-contracts) | event-fed local copies and the consumed contracts | Accepted (2026-10-17) |
| [0004](/docs/adr/0004-cloudevents-envelope-and-type-catalogue) | CloudEvents envelope and type catalogue | Accepted (2026-10-17) |
| [0005](/docs/adr/0005-persistence-and-evaluation-semantics) | persistence and evaluation semantics | Accepted (2026-10-17) |
| [0006](/docs/adr/0006-postgres-and-kafka-are-the-only-runtime) | Postgres and Kafka are the only runtime | Accepted (2026-10-17) |
| [0007](/docs/adr/0007-mcp-server-adoption) | a read-only MCP server | Accepted (2026-10-18) |
| [0008](/docs/adr/0008-analytics-read-side) | Analytics read side: a projector and a hint-adoption report over a separate analytical database | Accepted (2026-10-18) |
| [0009](/docs/adr/0009-a2a-inbound-adapter) | A2A inbound adapter | Accepted (2026-10-29) |
| [0010](/docs/adr/0010-adopt-the-fleet-rest-api-guideline) | Adopt the fleet REST API guideline | Accepted (2026-11-01) |
| [0011](/docs/adr/0011-agent-authority-levels-and-complete-mcp-surface) | Agent authority levels and complete MCP surface | Accepted (2026-11-02) |
| [0012](/docs/adr/0012-pick-a-first-class-interleaving-candidate) | PICK is a first-class interleaving candidate | Accepted (2026-11-05) |
| [0013](/docs/adr/0013-every-problem-type-has-a-replay-class) | Every problem type has a replay class; a retryable refusal is not stored | Accepted (2026-11-20), amended 2026-11-21 |
| [0014](/docs/adr/0014-adopt-the-fleet-observability-standard) | Adopt the fleet observability standard: OTLP/gRPC traces and metrics, HTTP RED middleware, trace-context logs, Prometheus exposition kept | Accepted (2026-11-28) |
| [0015](/docs/adr/0015-telemetry-setup-on-every-binary) | Telemetry.Setup on every binary: mcp, a2a, ti-projector and ti-reports adopt ADR 0014; Kafka consumers continue the producer trace | Accepted (2026-12-12) |
| [0016](/docs/adr/0016-fleet-observability-standard-v2) | Fleet observability standard v2: database, producer and tool spans; value-free error text | Accepted (2026-12-25) |
