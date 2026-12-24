---
id: analytics-read-side
title: Analytics read side
sidebar_label: Analytics read side
sidebar_position: 5
description: "The asrs-control projector and reports: what is projected from the context's own analytics twin, the AS/RS performance report, its fields, the environment, the chart flags (analytics.enabled, analytics.colocate) and what is deliberately not reported."
---

# Analytics read side

Decision record: [ADR 0006](/docs/adr/0006-analytics-read-side). Two optional binaries, off by default in the chart,
turn this context's **own** facts into a per-AS/RS, per-day report. They read no sibling's topic and call no sibling;
they never touch the OLTP database, MQTT or the PLC link. The KPI definitions are in
[WCS KPI definitions](./wcs-kpi-definitions).

| Binary | Role | Port |
| --- | --- | --- |
| `cmd/asrs-projector` | the only writer of a separate analytical Postgres; consumes `warehouse.asrs-control.analytics` under `ANALYTICS_CONSUMER_GROUP` (default `asrs-control-analytics`) | `:8091` (`/healthz`, `/readyz`) |
| `cmd/asrs-reports` | read-only HTTP over the analytical database, no auth | `:8092` |

## What is projected

| Event (`com.warehouse.wes.asrs-control.<entity>.<Name>`) | Table | Used for |
| --- | --- | --- |
| `storagejob.ContainerStored` | `store_facts` | containers stored per port and day |
| `storagejob.ContainerPresentedAtPort` | `presentation_facts` | containers presented per port and day |
| `storagejob.StorageJobFailed` | `job_failures` | failed jobs by reason |
| `equipmentunit.EquipmentStateChanged` | `unit_state_changes` | FEM 9.222 downtime (HELD intervals), faults, MTTR |
| `asrs.AsrsCapacityChanged` | `capacity_samples` | the unit count n and the operating time (`open_jobs > 0`) |

The free-form `reference`, the scanned container id and the PLC timestamp are not read. A message that is not CloudEvents
1.0, or of a type that is not projected (including the future `storagejob.PortReleased`), is skipped with a sampled WARN;
deterministic poison goes to `warehouse.asrs-control.analytics.dlq`; a transient failure is retried forever.

## `GET /reports/asrs-performance?from=&to=&asrs_id=`

`from` and `to` are UTC dates, both inclusive; neither means the 30 days ending today, and at most 366 days. `asrs_id`
narrows to one AS/RS. A bad range is a `400` `invalid-report-range` problem. The body is snake_case: `from`, `to`,
`asrs_id` (the filter, or `null`), `rows`, `not_yet` and `freshness`; one row per AS/RS and UTC day that has any fact or
any HELD interval (an empty range is `"rows": []`):

| Field | Meaning |
| --- | --- |
| `asrs_id`, `day` | the AS/RS and the UTC day of each fact's own business instant |
| `containers_stored`, `containers_presented` | the day's `ContainerStored` and `ContainerPresentedAtPort` |
| `throughput_per_hour` | their sum over the observed hours of the day |
| `ports` | per port: `port_id`, `containers_stored`, `containers_presented` |
| `jobs_failed`, `failures_by_reason`, `failures_other` | failed jobs; at most 5 reasons, most frequent first (ties by reason), the rest in `failures_other`, so the total is exact |
| `availability.units` | n, the identical aisles (units); `0` when none is known |
| `availability.observed_seconds`, `operating_seconds`, `downtime_seconds` | `tE`, `tBtr` and the sum of `tA` over the units |
| `availability.faults` | HELD intervals that closed that day |
| `availability.eta_e`, `eta_btr` | FEM 9.222 availability over time in service and over operating time; `null` without a denominator |
| `availability.mttr_seconds`, `mtbf_seconds`, `availability` | `null` on a day with no closed fault |
| `availability.downtime_sub_periods.ta1_seconds` .. `ta4_seconds` | always `null` today (WF-2) |
| `port_utilisation` | always `null` today (needs `storagejob.PortReleased`, ADR 0007) |

`not_yet` names those two KPIs and what each needs. `GET /reports/freshness` answers `{"as_of": ..., "lag_seconds": ...}`,
both `null` until the first event. The REST reference is generated from `apis/openapi.yaml` (tag `reports`).

## Chart and environment

`analytics.enabled` (default `false`) renders the read side; with it off the render is byte-identical to a release that
never heard of it. `analytics.colocate` (default `false`) picks the layout:

| `analytics.colocate` | Workloads | Pods |
| --- | --- | --- |
| `false` | `<release>-projector` and `<release>-reports` Deployments | 2 |
| `true` | one `<release>-analytics` Deployment, containers `projector` and `reports` | **1** |

The `<release>-reports` ClusterIP Service (port 80) and the opt-in `analytics.reports.route.enabled` Kong route
(`/api/asrs-control/reports`, rewritten to `/reports`) are the same in both layouts. Enabling needs
`analytics.database.projectorUrl` or `analytics.database.existingSecret` (the Secret holds `ANALYTICS_DATABASE_URL` and
`ANALYTICS_READER_DATABASE_URL`) and `kafka.brokers`; colocation needs both replica counts at 1; the chart refuses to
render otherwise. The projector never gets the OLTP `DATABASE_URL`; the reports container gets neither Kafka nor the
writer DSN.

| Variable | Binary | Default |
| --- | --- | --- |
| `ANALYTICS_DATABASE_URL` | projector (required, direct DSN: it runs the migrations) | |
| `KAFKA_BROKERS` | projector (required) | |
| `ANALYTICS_CONSUMER_GROUP` | projector | `asrs-control-analytics` |
| `ADMIN_ADDR` | projector | `:8091` |
| `ANALYTICS_READER_DATABASE_URL` | reports (falls back to `ANALYTICS_DATABASE_URL` for local runs) | |
| `HTTP_ADDR` | reports | `:8092` |
| `LOG_LEVEL`, `OTEL_SERVICE_NAME` (`asrs-control-projector` / `asrs-control-reports`), `OTEL_EXPORTER_OTLP_ENDPOINT`, `SERVICE_VERSION`, `ENVIRONMENT` | both | as the other binaries |

## Not reported

Port utilisation (needs `storagejob.PortReleased`, ADR 0007) and the FEM 9.222 downtime sub-periods tA1 to tA4 (need the
WF-2 alarm lifecycle): the report says `null` and `not_yet`, never a proxy.
