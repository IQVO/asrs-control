---
paths:
  - "cmd/asrs-projector/**"
  - "cmd/asrs-reports/**"
  - "analytics/**"
  - "internal/analytics/**"
  - "internal/adapters/outbound/analyticsstore/**"
  - "internal/adapters/inbound/kafka/**"
  - "internal/adapters/inbound/reportshttp/**"
  - "charts/asrs-control/templates/analytics-*"
  - "charts/asrs-control/templates/_analytics.tpl"
---

# Analytics read side (projector + reports)

Record: `docs/adr/0006-analytics-read-side.md`. KPI definitions: `docs/docs/operations/wcs-kpi-definitions.md`. The read
side consumes the facts this context already publishes; do not change the encoder, the outbox or the `.events` contract
from here.

- Source: ONLY `warehouse.asrs-control.analytics` (never `.events`, never a sibling's topic, never a REST or MCP call to a
  sibling; `internal/architecture/analytics_fitness_test.go` enforces it). The projected types are `report.Kinds` (ADR 0006 plus ADR 0007 decision 2), dispatched on the FULL
  CloudEvents `type` (`internal/adapters/inbound/kafka/analytics_decode.go`); anything else (a later wave's
  `PortReleased`, non-CloudEvents) is skipped with a sampled WARN.
- **No PII, no free text**: ids, codes, counts and instants only. Never read or store `reference`, the scanned container id,
  the PLC timestamp or a rack position. `reason`, `job_kind`, `scan_result` and `state` are stored normalised
  (`report.Normalize*`), `UNRECOGNISED` otherwise.
- `cmd/asrs-projector` is the ONLY writer of the SEPARATE analytical database (`ANALYTICS_DATABASE_URL`, `KAFKA_BROKERS`,
  `ANALYTICS_CONSUMER_GROUP` default `asrs-control-analytics`, `ADMIN_ADDR` `:8091`). It never opens the OLTP database,
  MQTT or the PLC link. `cmd/asrs-reports` (`HTTP_ADDR` `:8092`) reads through a read-only pool
  (`ANALYTICS_READER_DATABASE_URL`, falling back to `ANALYTICS_DATABASE_URL`).
- Dedupe on the CloudEvents `id` and the fact write are ONE analytical-database transaction (`Projection.Apply`); test
  atomicity with a trigger that RAISEs (`postgres_integration_test.go`).
- Delivery policy: dead-letter ONLY deterministic poison (bad payload, subject mismatch, missing field, Postgres class
  22/23) to `warehouse.asrs-control.analytics.dlq`; retry transient failures forever with capped backoff.
- `internal/analytics/report` is pure and imports no other internal package (arch test). SQL only selects and counts; the
  vocabulary, the bound of 5 failure reasons, the HELD-interval arithmetic, the FEM 9.222 formulas, range rules and the
  freshness lag live there, in `make mutation` and in the coverage scope. A figure the facts cannot support is `null` and
  listed in `report.NotYet()`, never a proxy. One contract suite (`analyticsstore/contract_test.go`) runs against
  `MemoryStore` and Postgres: change both twins together. `features/analytics_reports.feature` drives the REAL outbox
  encoder into the REAL projector consumer and the REAL reports router.
- `analytics/migrations` is embedded (`analytics/migrations.go`), additive, with down files; never edit an applied
  migration, add the next number.
- Reports are unauthenticated, read-only GETs under `/reports/...` (plus `/healthz`, `/readyz`), **snake_case**, UTC days,
  `from`/`to` inclusive dates. Any route change edits `apis/openapi.yaml` (tag `reports`) and regenerates the REST
  reference in the same commit.
- Chart: the `analytics:` block is opt-in and `analytics.colocate` runs both binaries as two containers of ONE pod
  (`charts/asrs-control/templates/_analytics.tpl` is the single source of each container); keep `tests/test_analytics.py` green and the
  default render byte-identical.
