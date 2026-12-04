-- asrs-control analytics read model (ADR 0006).
--
-- This is the ANALYTICAL database, separate from the OLTP database. It is
-- written only by cmd/asrs-projector and read (read-only) by cmd/asrs-reports.
-- Everything here is a projection of this context's own analytics twin
-- (warehouse.asrs-control.analytics), not a source of truth, and can be
-- dropped and rebuilt from the topic.
--
-- NO PII, no free text: ids, codes, counts and instants only. The free-form
-- `reference`, the scanned container id and the PLC timestamp are not stored.

-- Idempotency: every applied CloudEvents id is recorded here exactly once, in
-- the SAME transaction as its effect on a fact table. occurred_at is the
-- event's CloudEvents `time` (the basis of /reports/freshness).
CREATE TABLE analytics_processed_events (
    event_id    TEXT        PRIMARY KEY,
    event_type  TEXT        NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    applied_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per store job, from storagejob.ContainerStored.
CREATE TABLE store_facts (
    storage_job_id TEXT        PRIMARY KEY CHECK (storage_job_id <> ''),
    asrs_id        TEXT        NOT NULL CHECK (asrs_id <> ''),
    container_id   TEXT        NOT NULL CHECK (container_id <> ''),
    port_id        TEXT        NOT NULL CHECK (port_id <> ''),
    stored_at      TIMESTAMPTZ NOT NULL,
    event_id       TEXT        NOT NULL
);

-- One row per retrieve job, from storagejob.ContainerPresentedAtPort.
-- scan_result is READ, NO_READ, MISMATCH or UNRECOGNISED.
CREATE TABLE presentation_facts (
    storage_job_id TEXT        PRIMARY KEY CHECK (storage_job_id <> ''),
    asrs_id        TEXT        NOT NULL CHECK (asrs_id <> ''),
    port_id        TEXT        NOT NULL CHECK (port_id <> ''),
    container_id   TEXT        NOT NULL CHECK (container_id <> ''),
    presented_at   TIMESTAMPTZ NOT NULL,
    scan_result    TEXT        NOT NULL CHECK (scan_result <> ''),
    event_id       TEXT        NOT NULL
);

-- One row per storagejob.StorageJobFailed. reason and job_kind are stored
-- normalised (a bounded vocabulary, UNRECOGNISED otherwise); plc_reason is the
-- PLC's bare code.
CREATE TABLE job_failures (
    event_id       TEXT        PRIMARY KEY,
    storage_job_id TEXT        NOT NULL CHECK (storage_job_id <> ''),
    asrs_id        TEXT        NOT NULL CHECK (asrs_id <> ''),
    job_kind       TEXT        NOT NULL CHECK (job_kind <> ''),
    reason         TEXT        NOT NULL CHECK (reason <> ''),
    plc_reason     TEXT        NOT NULL DEFAULT '',
    failed_at      TIMESTAMPTZ NOT NULL
);

-- One row per equipmentunit.EquipmentStateChanged: the FEM 9.222 downtime
-- source (HELD to the next other state).
CREATE TABLE unit_state_changes (
    event_id       TEXT        PRIMARY KEY,
    asrs_id        TEXT        NOT NULL CHECK (asrs_id <> ''),
    unit_id        TEXT        NOT NULL CHECK (unit_id <> ''),
    aisle          INTEGER     NOT NULL,
    state          TEXT        NOT NULL CHECK (state <> ''),
    previous_state TEXT        NOT NULL DEFAULT '',
    changed_at     TIMESTAMPTZ NOT NULL
);

-- One row per asrs.AsrsCapacityChanged: units_total gives n and open_jobs > 0
-- the FEM 9.222 operating time tBtr.
CREATE TABLE capacity_samples (
    event_id        TEXT        PRIMARY KEY,
    asrs_id         TEXT        NOT NULL CHECK (asrs_id <> ''),
    units_total     INTEGER     NOT NULL CHECK (units_total >= 0),
    units_available INTEGER     NOT NULL CHECK (units_available >= 0),
    open_jobs       INTEGER     NOT NULL CHECK (open_jobs >= 0),
    measured_at     TIMESTAMPTZ NOT NULL,
    CONSTRAINT capacity_samples_available_within_total CHECK (units_available <= units_total)
);

-- The reports filter each fact on its business instant.
CREATE INDEX idx_store_facts_stored_at ON store_facts (stored_at);
CREATE INDEX idx_presentation_facts_presented_at ON presentation_facts (presented_at);
CREATE INDEX idx_job_failures_failed_at ON job_failures (failed_at);
CREATE INDEX idx_unit_state_changes_unit ON unit_state_changes (asrs_id, unit_id, changed_at);
CREATE INDEX idx_capacity_samples_asrs ON capacity_samples (asrs_id, measured_at);
CREATE INDEX idx_analytics_processed_events_occurred_at ON analytics_processed_events (occurred_at);
