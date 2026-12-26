---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

| ADR | Title | Status |
| --- | --- | --- |
| [0001](0001-asrs-control-bounded-context.md) | asrs-control is a bounded context of the warehouse fleet | Accepted (2026-11-20) |
| [0002](0002-telegram-conformance-and-aisle-scheduling.md) | Telegram conformance, the layout file and one job per aisle unit | Accepted (2026-11-20) |
| [0003](0003-cloudevents-envelope-and-type-catalogue.md) | CloudEvents 1.0 as the mandatory event envelope, and the type catalogue | Accepted (2026-11-20) |
| [0004](0004-adopt-the-fleet-opentelemetry-standard.md) | Adopt the fleet OpenTelemetry standard | Accepted (2026-11-20); supersedes ADR 0001's OpenTelemetry deferral |
| [0005](0005-read-only-mcp-server-and-a2a-agent.md) | A read-only MCP server and a read-only A2A agent | Accepted (2026-11-20) |
| [0006](0006-analytics-read-side.md) | Analytics read side: a projector and a reports binary over the context's own analytics twin | Accepted (2026-12-04) |
| [0007](0007-a-mismatched-position-is-blocked.md) | A mismatched rack position is blocked; a displaced container at a port is a fact | Accepted (2026-12-13); supersedes the last "Known limits" bullet of ADR 0002 |
| [0008](0008-the-analytics-consumer-waits-for-its-topic-before-joining.md) | The projector's analytics consumer waits for `warehouse.asrs-control.analytics` to exist before building its reader and joining its group (kafka-go joins inside `NewReader`; a topic missing then is never picked up): metadata poll, 250 ms to 5 s backoff, no upper bound, never creates the topic, `/readyz` unchanged; red-first integration test | Accepted (2026-12-13) |
| [0009](0009-observability-standard-v2.md) | Observability standard v2: one HTTP chain, traced Postgres, MCP and dead-letter spans, no input data in logs or spans | Accepted (2026-12-25); extends ADR 0004 |
