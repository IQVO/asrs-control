Feature: The AS/RS performance report (analytics read side, ADR 0006)
  The projector reads this context's OWN analytics twin and nothing else; the REAL outbox encoder writes the
  CloudEvents, the REAL consumer projects them and the REAL reports router answers per UTC day: containers stored
  and presented per port, failed jobs by reason, and FEM 9.222 availability from the unit's HELD intervals. Ids,
  codes and counts only: no reference and no PLC timestamp.

  Background:
    Given an AS/RS "ASRS1" with 1 aisle, 1 level and 2 slots, double-deep

  Scenario: Before any event the report is empty, its freshness unknown and its nulls documented
    When the analytics projector has read the published events
    And the AS/RS performance report is requested from "2026-11-20" to "2026-11-20"
    Then the report answers 200
    And the report has 0 rows
    And the report freshness is unknown
    And the report lists "port_utilisation" as not yet computable
    And the report lists "downtime_sub_periods" as not yet computable

  Scenario: Containers stored and presented are counted per port and day
    Given containers "A" and "B" are stored through "IN1"
    When container "A" is requested for retrieval
    And the PLC completes the pending command
    And the output port "OUT1" reads "A"
    And the analytics projector has read the published events
    And the AS/RS performance report is requested from "2026-11-20" to "2026-11-20"
    Then the report has 1 row
    And the report row of "ASRS1" on "2026-11-20" shows:
      | containers_stored    | 2    |
      | containers_presented | 1    |
      | jobs_failed          | 0    |
      | port_utilisation     | null |
      | throughput_per_hour  | 0.125 |
    And the report freshness is 79200 seconds behind
    And the report body names no reference, scanned container or PLC timestamp

  Scenario: A cancelled queued job is a failure of its reason
    Given container "A" is requested for storage through "IN1"
    And container "B" is requested for storage through "IN1"
    When the job of "B" is cancelled
    And the analytics projector has read the published events
    And the AS/RS performance report is requested from "2026-11-20" to "2026-11-20"
    Then the report row of "ASRS1" on "2026-11-20" shows:
      | jobs_failed    | 1 |
      | failures_other | 0 |
      | containers_stored | 0 |

  Scenario: A held unit is FEM 9.222 downtime and its closing is one fault
    When the unit "A1" reports "HELD"
    And the clock advances 120 minutes
    And the unit "A1" reports "IDLE"
    And the analytics projector has read the published events
    And the AS/RS performance report is requested from "2026-11-20" to "2026-11-20" for "ASRS1"
    Then the report row of "ASRS1" on "2026-11-20" shows:
      | availability.units                          | 1       |
      | availability.observed_seconds               | 86400   |
      | availability.downtime_seconds               | 7200    |
      | availability.faults                         | 1       |
      | availability.eta_e                          | 0.91667 |
      | availability.mttr_seconds                   | 7200    |
      | availability.downtime_sub_periods.ta1_seconds | null  |
      | availability.downtime_sub_periods.ta4_seconds | null  |

  Scenario: A replayed projection counts every fact once
    Given container "A" is stored through "IN1"
    When the analytics projector has read the published events
    And the analytics projector has read the published events
    And the AS/RS performance report is requested from "2026-11-20" to "2026-11-20"
    Then the report row of "ASRS1" on "2026-11-20" shows:
      | containers_stored | 1 |
