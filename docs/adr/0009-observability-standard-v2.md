# 9. Observability standard v2

Status: Accepted (2026-12-25). Extends ADR 0004; no API, event, schema or environment contract changes.

## Context

ADR 0004 brought traces, metrics and correlated logs. The fleet's second standard closes what it left open: Postgres
was not traced, probes other than `/healthz` produced spans and log lines, MCP tool calls and dead-letter publishes had
no span, and some error texts that quote input data reached logs and spans.

## Decision

- `internal/adapters/httpobs` is the one HTTP chain of every server (RequestID, otelchi, request duration, access log).
  `/healthz` and `/readyz` produce no span, metric or access log. It replaces `inbound/requestlog`.
- `internal/adapters/outbound/pgtrace` opens every pool with otelpgx and its pool statistics. otelpgx only ever sees an
  error's SQLSTATE; query parameters are never recorded.
- Every MCP `tools/call` has one span `mcp.tool <name>`; unregistered names are `unknown`, and A2A skill ids are bounded
  the same way. Neither records client text.
- A dead-letter publish has a producer span, and the message carries that span's `traceparent`.
- `internal/errdesc` describes errors for logs and spans: JSON, timestamp and Postgres errors lose their quoted value.
  It imports only the standard library, so the inbound adapters may import it (the MCP and A2A dependency rules allow
  this one package). Consumer decode failures no longer embed the payload, in logs, spans or `x-dlq-error`. A Postgres
  rejection keeps its full cause in `x-dlq-error` only.

MQTT 3.1.1 has no message headers, so a telegram carries no trace context: the up telegram starts a new trace and the
down telegram's span stays in asrs-control.
