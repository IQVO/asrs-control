---
id: wcs-kpi-definitions
title: WCS KPI definitions
sidebar_label: WCS KPI definitions
sidebar_position: 6
description: "The WCS KPI standard of the three controllers in FEM 9.222 and VDI 4486 vocabulary: formulas, the facts each uses, what is computable today and what is a documented null."
---

# WCS KPI definitions

The one vocabulary for the numbers the three WCS controllers (asrs-control, amr-fleet-control, material-flow-control)
report from their analytics read side (W0.7). Decision record: [ADR 0006](/docs/adr/0006-analytics-read-side). This repository
implements the asrs-control rows; the other rows are the definitions amr-fleet-control and material-flow-control
implement in their own pilots, written here first so the three read the same way. The canonical copy for the network is
`docs/wcs/kpi.md` of warehouse-docs; this file is the part a controller's operator needs next to its own reports.

**Window and instants.** A window W is a UTC hour or day. Every instant comes from the payload (`stored_at`,
`presented_at`, `changed_at`, ...), never from the CloudEvents `time`; `time` only drives the freshness of the report.
The observed time of the present day ends at now.

## Sources and what was read

| Source | Read? | Used for |
| --- | --- | --- |
| FEM 9.222 (06.1989), sections 3.4 to 3.6, 4.6.3, 7.3 | yes, in full | downtime `tA = tA1 + tA2 + tA3 + tA4`; times `tR`, `tBer`, `tBtr`, `tE = tBer + tBtr`; availability `eta_Btr` and `eta_E`; the series/parallel weight `k_i`; `A = MTBF / (MTBF + MTTR)`; the rule that an automatic repeat with no manual intervention is not counted (4.6.3); the worked example of 7.3 |
| VDI 4486 | **catalogue abstract only, NOT read** | the name "performance availability" only. The mfc row below is the plan's operational reading and is labelled so until someone reads the standard |

## FEM 9.222 vocabulary

| Symbol | Meaning | In the reports |
| --- | --- | --- |
| `tR` | unattended time (switched off) | not published: none is subtracted |
| `tBer` | standby time | not published |
| `tBtr` | operating time | `operating_seconds`: seconds of the window with `open_jobs > 0` (asrs), `legs_active + legs_queued > 0` (amr) |
| `tE` | time in service, `tBer + tBtr` | `observed_seconds`: the window up to now (`tR` unknown, so `tE` = the window) |
| `tA` | downtime, `tA1 + tA2 + tA3 + tA4` | `downtime_seconds`: sum of the unit downtimes (element-seconds) |
| `tA1` | fault to the start of the search by the responsible personnel | `null` (WF-2) |
| `tA2` | time to find the cause | `null` (WF-2) |
| `tA3` | time to prepare and organise the correction | `null` (WF-2) |
| `tA4` | time to clear the fault or resume operations | `null` (WF-2) |
| `eta_E` | availability over time in service, `(tE - sum k_i * tA_i) / tE` | `eta_e` |
| `eta_Btr` | availability over operating time, `(tBtr - sum k_i * tABtr_i) / tBtr`, only the downtime inside operating time | `eta_btr` |
| `k_i` | 1 for elements in series, `1/n` for one of n identical parallel parts | `1/n` over the n identical aisles (asrs units) or robots |
| `MTTR`, `MTBF`, `A` | mean time to repair, between failures; `A = MTBF / (MTBF + MTTR)` | `mttr_seconds`, `mtbf_seconds`, `availability` |

Worked example (FEM 9.222 section 7.3, pinned by `TestEtaEReproducesTheFEM73Example`): elements in series (`k = 1`) with
3, 5, 10 and 5 hours of downtime in 100 hours of service: `eta_E = (100 - 23) / 100 = 77 percent`.

## KPI table

"Facts" are published today. "Missing" is what a figure needs that no fact carries; such a figure is `null` on the wire,
never a proxy and never a zero.

| KPI | Formula | Controller | Facts used | Missing |
| --- | --- | --- | --- | --- |
| Availability, FEM 9.222 | `eta_E = (tE - sum k_i * tA_i) / tE`; `eta_Btr = (tBtr - sum k_i * tABtr_i) / tBtr`; `k_i = 1/n` over n identical aisles (asrs units) or robots. Unit downtime `tA_i`: the HELD intervals of an asrs unit (HELD to the next other state); an amr robot fault interval (`error_types` non-empty, or `connection` not online, to the next online without errors; charging is NOT downtime) | asrs, amr | `EquipmentStateChanged`, `AsrsCapacityChanged`; amr `RobotStateChanged`, `FleetCapacityChanged` | the four sub-periods `tA1..tA4`: today a fault shows only its start and end. WF-2's `raised_at`, `acknowledged_at`, `recovery_started_at`, `cleared_at` give `tA1` = raised to acknowledged, `tA2 + tA3` = acknowledged to recovery started, `tA4` = recovery started to cleared; an optional `cause_identified_at` would split `tA2` and `tA3`. Until then the report gives `tA` and MTTR and the sub-period fields are `null` |
| MTTR, MTBF | `MTTR = mean(tA)` of the faults closed in W (the whole fault, not its clipped part); `MTBF = (n * tE - sum tA) / faults`; `A = MTBF / (MTBF + MTTR)`. An automatic retry that never enters HELD or a fault is not a fault (FEM 4.6.3) | all | as above | amr deadlock end: `fleetmap.DeadlockResolved` (not published) |
| Performance availability (VDI 4486, the plan's operational reading) | `due_time_compliance` = transports completed with `completed_at <= due_by`, over completed plus failed, per `purpose` and day; a failed transport is a miss | mfc | `TransportAccepted.due_by`, `TransportCompleted.completed_at`, `TransportFailed` | VDI 4486 text not read: labelled "operational reading" |
| Throughput per hour | asrs `ContainerStored` + `ContainerPresentedAtPort` per `asrs_id` and `port_id`; amr `LegCompleted` per `fleet_id`; mfc `TransportCompleted` per `destination` and `purpose` | all | `stored_at`, `presented_at`, `completed_at` | none |
| Leg time | `completed_at - assigned_at` per leg (mean, p95 per fleet); split `pickup_wait = picked_up_at - assigned_at`, `carry = completed_at - picked_up_at` | amr | `LegAssigned`, `ContainerPickedUp`, `LegCompleted` | the request instant: this is assignment to completion |
| Robot utilisation | seconds in state EXECUTE and not charging, over seconds online and not in fault, per robot and fleet mean | amr | `RobotStateChanged` ordered by `changed_at` | the `connection` values are listed from `internal/domain/robot` of amr-fleet-control, not checked here |
| Port utilisation | `sum over a port of (PortReleased.released_at - ContainerPresentedAtPort.presented_at) / W` | asrs | `ContainerPresentedAtPort.presented_at` | **`storagejob.PortReleased`** (new, ADR 0007): the PLC reports no container removal. `port_utilisation` is `null` |
| Container wait at station | `dwell = accepted_at of the next TransportAccepted(container_id, source = station_id) - ContainerArrivedAtStation.arrived_at`, mean and p95 per station | mfc | `ContainerArrivedAtStation`, `TransportAccepted` | the station leave instant: dwell includes the time to request the onward transport; queue wait before admission is not separable. A proxy, labelled |
| Station saturation (support) | share of W with `occupied >= buffer_limit`, from consecutive `SubsystemCapacityChanged` per `subsystem_id` | mfc | `SubsystemCapacityChanged` | none |

## What asrs-control reports today

`GET /reports/asrs-performance` (see [Analytics read side](./analytics-read-side)): throughput per port and day,
`throughput_per_hour`, failed jobs by reason, and for every AS/RS and day `units`, `observed_seconds`,
`operating_seconds`, `downtime_seconds`, `faults`, `eta_e`, `eta_btr`, `mttr_seconds`, `mtbf_seconds` and `availability`.
**Not yet** (listed in the body's `not_yet`): `port_utilisation` (needs `storagejob.PortReleased`) and
`downtime_sub_periods` (`ta1_seconds` to `ta4_seconds`, need the WF-2 alarm lifecycle).

Reading notes an operator needs:

- A unit is **down** while HELD, the PackML state the PLC reports when it holds the unit. IDLE and EXECUTE are service. A
  held unit with an empty aisle looks the same as a fault until WF-2 publishes causes.
- `n` is the larger of the newest sampled `units_total` and the distinct units seen; a unit that never changed state
  adds no downtime. With no unit known, `eta_e` is `null`.
- `eta_btr` is `null` while `operating_seconds` is zero (nothing was open, so there is no operating time to take a ratio
  of).
- A fault is counted on the day it **closes**; a fault open at the end of the day adds its downtime and no fault yet.
