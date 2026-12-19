# 6. Analytics read side: a projector and a reports binary over the context's own analytics twin

Status: Accepted (2026-12-04). Additive: no published payload, topic, OLTP table or REST route of the api changes. Adds
two binaries (`cmd/asrs-projector`, `cmd/asrs-reports`), one analytical-database migration set (`analytics/migrations`),
one read-only report route (plus the freshness probe of the read side), a default-off chart component and a second,
separate database. This is the PILOT of plan item W0.7 for the three WCS controllers (asrs-control first, then
amr-fleet-control and material-flow-control); it copies the shape of customer-ordering ADR 0018 and the colocation
pattern of warehouse-infra ADR 0012. Implemented on `develop` (status updated 2026-12-18 from Proposed; see commit 1666a84).

## Context

The WCS controllers publish every fact twice: once on `warehouse.asrs-control.events` and once, with the same CloudEvents
`id`, `type` and `data`, on `warehouse.asrs-control.analytics` (ADR 0003). Nothing reads the analytics twin: no
consumer, no history, no number an operator or a plan can compare against the standard that WCS availability is
measured by. The network baseline asks for throughput, failure reasons and availability per storage and retrieval
machine, in the vocabulary of FEM 9.222 (availability, downtime, MTTR, MTBF) so that a number means what the
standard says it means.

Every figure below that this context can compute is derivable from the facts listed in `report.Kinds` (the five
below; ADR 0007 decision 2 adds the two positionblock facts). So, as in the
pilots, **nothing new is published**: the projector reads back the twin the service already writes. Two figures need a
fact that does not exist yet; they are reported as documented nulls (section 2), not guessed.

## Decision

### 1. What is projected

The projector consumes ONLY `warehouse.asrs-control.analytics` (never `.events`, never a sibling's topic; enforced by
`internal/architecture/analytics_fitness_test.go`) and never calls a sibling over REST or MCP. It dispatches on the FULL
CloudEvents `type` (`com.warehouse.wes.asrs-control.<entity>.<Event>`); a type it does not project (a later wave's
`PortReleased`, the WF-2 alarm lifecycle) is skipped with a sampled WARN, so a new fact never breaks it.

| type (entity.Event) | payload fields read | fact table |
| --- | --- | --- |
| `storagejob.ContainerStored` | `storage_job_id` (= subject), `asrs_id`, `container_id`, `port_id`, `stored_at` | `store_facts` (one row per job) |
| `storagejob.ContainerPresentedAtPort` | `storage_job_id`, `asrs_id`, `container_id`, `port_id`, `scan_result`, `presented_at` | `presentation_facts` (one row per job) |
| `storagejob.StorageJobFailed` | `storage_job_id`, `asrs_id`, `job_kind`, `reason`, `plc_reason`, `failed_at` | `job_failures` (one row per event) |
| `equipmentunit.EquipmentStateChanged` | `asrs_id`, `unit_id`, `aisle`, `state`, `previous_state`, `changed_at` (subject `<asrs_id>/<unit_id>`) | `unit_state_changes` |
| `asrs.AsrsCapacityChanged` | `asrs_id` (= subject), `units_total`, `units_available`, `open_jobs`, `measured_at` | `capacity_samples` |

**No PII and no free text, by construction.** The decoder has no field for, and the tables no column for: the free-form
`reference`, the scanned container id, the PLC timestamp, positions (invariant 6) and capacity position counts. Ids,
codes, counts and instants only. `reason`, `job_kind`, `scan_result` and `state` are stored NORMALISED
(`report.NormalizeReason` ...): a value outside the asyncapi enum becomes `UNRECOGNISED`, so the vocabulary is bounded
and a value added later is counted, never dropped and never stored verbatim.

The analytical database (`analytics/migrations/0001_asrs_control_facts`) also has `analytics_processed_events`
(`event_id` PK, `event_type`, `occurred_at`, `applied_at`): the dedupe set, `occurred_at` being the CloudEvents `time`,
the basis of the freshness lag. The model is order-independent: it stores facts; the report merges them.

### 2. The report and its KPIs

`GET /reports/asrs-performance?from=&to=&asrs_id=`: one row per AS/RS and UTC day of the **business instant in the
payload** (`stored_at`, `presented_at`, `failed_at`, `changed_at`, `measured_at`), never of the CloudEvents `time`.
snake_case, explicit nulls. The definitions live in `docs/docs/operations/wcs-kpi-definitions.md` (FEM 9.222 and VDI 4486
vocabulary); in short:

| KPI | Definition | Computable today |
| --- | --- | --- |
| Throughput | `containers_stored` + `containers_presented` per port and day; `throughput_per_hour` = total / observed hours of the day | yes |
| Failures | `jobs_failed`, `failures_by_reason` (at most 5, most frequent first, ties by reason) and `failures_other` | yes |
| Availability, FEM 9.222 | `eta_e = (tE - sum k_i * tA_i) / tE`, `k_i = 1/n` over the n identical aisles (units); `eta_btr` the same over operating time `tBtr` (seconds with `open_jobs > 0`) with the downtime inside it; `tA_i` = the HELD intervals of unit i | yes |
| MTTR, MTBF, A | `MTTR` = mean whole duration of the faults closed that day; `MTBF = (n * tE - sum tA) / faults`; `A = MTBF / (MTBF + MTTR)`; an automatic retry that never enters HELD is not a fault (FEM 4.6.3) | yes |
| Port utilisation | `sum(PortReleased.released_at - ContainerPresentedAtPort.presented_at) / W` | **no**: `port_utilisation` is `null` until `storagejob.PortReleased` exists (ADR 0007); no proxy |
| tA1..tA4 (FEM 9.222 downtime sub-periods) | the four periods of a fault: to the start of the search, to the cause, to the prepared correction, to the cleared fault | **no**: `downtime_sub_periods.ta1_seconds..ta4_seconds` are `null` until WF-2 publishes the alarm lifecycle; today a fault shows only its start and end |

`not_yet` in the body lists the two nulls and what each needs. A ratio with no denominator is `null`, never zero.
Choices this ADR makes that the plan left open:

- **`tE`** is the day's window up to now (`min(day end, now)`); FEM's unattended time `tR` is not published, so none is
  subtracted. **`n`** is the larger of the newest sampled `units_total` and the distinct units seen.
- **MTBF is per element**: `(n*tE - sum tA)/faults` (the design's `(tE - tA)/faults` for n = 1). With several identical
  aisles the plain formula would divide one aisle's time by the faults of all of them.
- **Faults are counted on the day they close.** A fault that spans midnight contributes its downtime to both days and
  its MTTR sample to the day it ends.
- **The carry-in**: the reader returns, per unit and per AS/RS, the newest fact before the range, so a fault that began
  the day before is not invisible.
- **Days are sparse**: a day with no fact and no fault has no row; an empty range is `rows: []` and an empty projection
  has `null` freshness. A day wholly in the future has no row.

Range rules are the fleet's: `from` and `to` are UTC dates, inclusive; both omitted = the 30 days ending today; `from`
after `to` or over 366 days is a 400 `invalid-report-range`. The route is a collection-shaped report,
`x-pagination-exempt: report`. SQL only selects and counts; the vocabulary, the bound of five, the interval arithmetic,
the FEM formulas, the range rules and the freshness lag live in `internal/analytics/report`, a pure package that imports no
other internal package (arch test), is in the coverage scope and in `make mutation` (this change adds it to the Makefile
loop and to the CI `mutation-fast` loop). A FEM 9.222 7.3 golden (3, 5, 10 and 5 hours of downtime in 100 hours of
series elements = 77 percent) pins `EtaE`. ONE contract suite runs against the in-memory twin and against real Postgres.

### 3. Delivery policy (the projector)

- Consumer group `ANALYTICS_CONSUMER_GROUP` (default `asrs-control-analytics`), fixed and stable; at-least-once, the
  offset is committed only after the message was handled. A brand-new group starts at the earliest offset, so the model
  rebuilds from retained history.
- **Dedupe and projection in ONE analytical-database transaction**: `INSERT ... ON CONFLICT DO NOTHING` into
  `analytics_processed_events`; the fact is written only if that insert claimed the id. A failure leaves neither
  (the trigger test in `postgres_integration_test.go`); a replay of an applied id is a no-op. A storage job counts once per
  kind even under a second event id.
- Not a CloudEvents 1.0 message, or a CloudEvent of a type that is not projected: skipped and committed past with a
  **sampled WARN** (the first, then at most one per minute with the count suppressed).
- **Dead-letter ONLY deterministic poison** (an undecodable payload, a subject that is not the aggregate id, a missing
  required field or instant, or a store rejection in Postgres class 22 or 23) to `warehouse.asrs-control.analytics.dlq`
  with `x-dlq-*` headers. A failed DLQ write is retried.
- **Transient failures** are retried forever with capped exponential backoff and never dead-lettered.

### 4. The binaries

- `cmd/asrs-projector`: the ONLY writer of the analytical database. Env: `ANALYTICS_DATABASE_URL` (required, a direct
  DSN: it runs the embedded migrations), `KAFKA_BROKERS` (required), `ANALYTICS_CONSUMER_GROUP`, `ADMIN_ADDR` (default
  `:8091`, `/healthz` and `/readyz`), `LOG_LEVEL`, `OTEL_*`, `SERVICE_VERSION`, `ENVIRONMENT`. It never opens the OLTP
  database, MQTT or the PLC link.
- `cmd/asrs-reports`: read-only HTTP on `HTTP_ADDR` (default `:8092`): `GET /reports/asrs-performance`,
  `GET /reports/freshness`, `/healthz`, `/readyz`. It reads `ANALYTICS_READER_DATABASE_URL` through a pool whose sessions
  default to read-only transactions with a 15 s statement timeout. No Kafka, no OLTP database, no call to any sibling,
  **no auth** (fleet decision; none is added). Errors are problem+json with the asrs-control `type` namespace and `code`.
- Both ship in the one image (the Dockerfile builds every `cmd/*`).

### 5. Packaging: one pod (`analytics.colocate`)

The chart gains an opt-in `analytics:` block (`analytics.enabled: false`; with it off the render is byte-identical to
before, `test_analytics.py`). Following warehouse-infra ADR 0012 (`agents.colocate`), `analytics.colocate` (default
`false`) puts the projector and the reports container in ONE `<release>-analytics` Deployment instead of two:

| | pods per controller | cluster (3 controllers) |
| --- | --- | --- |
| `analytics.colocate: false` (the fleet's shape) | 2 (`-projector`, `-reports`) | +6 |
| `analytics.colocate: true` (recommended) | 1 (`-analytics`, two containers) | **+3** |

The cluster is near its 110-pod ceiling per node (ADR 0011 of warehouse-infra), which is why the recommended default
for the three controllers is the single pod; warehouse-infra sets `analytics.colocate: true` from the first deploy. The
two containers are defined once (`templates/_analytics.tpl`) and rendered in either layout, so they cannot drift. The
one pod holds both the writer and the reader DSN; both already live in one Secret (`<release>-analytics-db`, keys
`ANALYTICS_DATABASE_URL` and `ANALYTICS_READER_DATABASE_URL`), so no credential reaches a pod that did not have it
before; the reader role stays read-only at the database and the reports pool is read-only per session. Colocation
needs both replica counts at 1 (the chart refuses otherwise). The reports Service always has the same name and a named
`targetPort`, so its consumers do not notice the layout. A Kong route (`/api/asrs-control/reports`, rewritten to
`/reports`, `regex-priority` 10) is opt-in.

The chart refuses `analytics.enabled` without an analytical database source or without `kafka.brokers`, and refuses the
reserved `extraEnv` names. Nothing in the api, its relay, its consumers or its tables changes.

## Consequences

- The `.analytics` twin gains one service-owned consumer group (`asrs-control-analytics`); its contract is unchanged.
  Rule 11 (every producer event has a consumer): none of the five asrs types this ADR projects carries
  `x-no-consumer-reason` (material-flow-control consumes all five; the positionblock facts of `report.Kinds`, ADR 0007
  decision 2, are consumed by exception-management), so no registry removal is due here; the ecosystem catalogue should list the
  projector as one more consumer of the twin.
- The model starts at the earliest retained offset; history before that is not in it.
- `apis/openapi.yaml` changes additively (two paths, schemas, a tag and prose). Pinned copies of this file in consumers,
  if any, refresh after this merges; none is known (material-flow-control consumes the asyncapi, not the REST reports).
- The reports use **snake_case** and explicit nulls, the one exception to this service's camelCase REST contract;
  confined to the `reports` tag and stated in the spec's description.
- Availability here is the machine's: HELD (the PLC holds the unit) is downtime, IDLE and EXECUTE are service. A
  unit held because its aisle has nothing to do is not distinguished from a fault until WF-2 publishes causes.
- A deploy needs a second database `asrs_control_analytics`, two roles, the DLQ topic and the consumer group above
  (warehouse-infra: `terraform/apps.yaml` `analytics: true`, `helm-values/asrs-control.yaml` with `analytics.enabled`,
  `analytics.colocate: true` and a node placement; not part of this change). The memory the pod asks for (two
  containers at 64 Mi request, 256 Mi limit) is not verified against the node.
- Follow-up in this repository (ADR 0007): `storagejob.PortReleased`, published by `confirmPortPickup`, switches
  `port_utilisation` on. The projector already skips it until then.

## Alternatives considered and rejected

- **Two Deployments (+6 pods)**: the fleet's shape, kept as the default of the flag; rejected as the recommended
  setting for the controllers because of the pod ceiling.
- **Read `warehouse.asrs-control.events`**: the same facts; the twin exists to keep analytics off the integration topic's
  consumer groups and retention, and the fleet's warehouse contexts read their `.analytics`.
- **Compute availability in SQL**: the interval arithmetic (carry-in, clipping, closing, k = 1/n) is exactly what must be
  mutation-tested; SQL only selects and counts.
- **Proxy port utilisation from presentation times**: without the instant the container leaves the port any proxy is a
  guess; the report says `null` and names what it needs.
- **Zero-fill the days**: a zero availability row on a day the projector did not exist would read as perfect uptime;
  sparse rows are honest.
