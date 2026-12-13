-- One row per PositionBlock (ADR 0007), folded from positionblock.StoragePositionBlocked and
-- positionblock.StoragePositionUnblocked, so the block history outlives the Kafka retention of
-- the analytics twin. Ids, codes and instants only: no rack position, and not who released it
-- (free text). Either fact may arrive first after a replay, so every column but the key is
-- nullable and each fact fills its own.
CREATE TABLE position_block_facts (
    block_id       TEXT        PRIMARY KEY CHECK (block_id <> ''),
    asrs_id        TEXT        NOT NULL CHECK (asrs_id <> ''),
    storage_job_id TEXT,
    reason         TEXT,
    blocked_at     TIMESTAMPTZ,
    unblocked_at   TIMESTAMPTZ
);

CREATE INDEX position_block_facts_asrs ON position_block_facts (asrs_id, blocked_at);
