# 7. A mismatched rack position is blocked; a displaced container at a port is a fact

Status: Proposed (2026-12-13). Supersedes the last "Known limits" bullet of ADR 0002 (a JOB_FAILED for
POSITION_OCCUPIED / CONTAINER_NOT_AT_POSITION means the map disagrees with the rack; the position is not
quarantined). Adds one published event type, `com.warehouse.wes.asrs-control.storagejob.ContainerDisplacedAtPort`.
No REST route, MCP tool, A2A skill, telegram or migration changes.

## Context

When the PLC and the StorageMap disagree about a rack position, the job fails `STORAGE_MAP_MISMATCH` and nothing
else happens: the next store may be assigned the same position and fail the same way, and a retrieve of a container
recorded there is re-dispatched to the same answer. Separately, a retrieve whose JOB_DONE puts its container on an
output port that the map still holds another container on (that pickup was never confirmed) only logged a WARN. The
scheduler already waits for a free port, so that branch is reached only when map and PLC already disagree.

## Decision

1. **Block the offending position.** A JOB_FAILED with a PLC reason that maps to `STORAGE_MAP_MISMATCH`
   (`POSITION_OCCUPIED`, `CONTAINER_NOT_AT_POSITION`, `POSITION_BLOCKED`), or a JOB_DONE the map cannot apply, blocks
   the job's offending position in the same aisle write: a store's target, a retrieve's or a reshuffle's source. The
   StorageMap keeps `blocked: position -> PLC reason` (`JOB_DONE_NOT_APPLICABLE` when the map refused a JOB_DONE),
   persisted in the map snapshot (JSONB; a row written before this decodes to an empty set, so no migration).
2. **A blocked position is out of use.** It is never assigned, nor is the back position behind a blocked front
   (the shuttle reaches the back through the front). It no longer counts in `positions_free`; the changed count
   leaves on the existing `AsrsCapacityChanged` in the same unit of work. A queued retrieve whose container sits on a
   blocked position, or behind a blocked front, fails `STORAGE_MAP_MISMATCH` at dispatch instead of being sent again.
   The map's record of the position (a container, if any) is kept as it is: the block records doubt, not a new truth.
3. **The PLC stays the physical truth at a port.** `CompleteRetrieve` still replaces the unconfirmed container on the
   port. The use case now raises `ContainerDisplacedAtPort {asrs_id, port_id, displaced_container_id, by_job_id,
   by_container_id, displaced_at}` (subject and key = `by_job_id`) through the outbox, on both topics. No rack
   position is in it (invariant 6). It has no consumer yet (`x-no-consumer-reason`).

## Not decided here

- **Unblocking.** The StorageMap has `Unblock` (refuses a position that is not blocked with
  `ErrPositionNotBlocked`; `ErrNotBlocked` is the unrelated "no container in front of a back position"). An operator
  command that calls it, and a fact that announces a block, would put a rack position outside the context, which
  invariant 6 (ADR 0001, seam decision 2) forbids in REST and in events. Exposing them needs its own decision: an
  amendment of invariant 6 for blocked positions, or an identifier that is not a rack position. Until then a blocked
  position stays blocked until the map row is corrected by hand.

## Consequences

- A disagreement costs one position until it is cleared, instead of one failed job per new assignment.
- `positions_free` may now fall with no job in flight; material-flow-control reads it as capacity (no contract change).
- The operator sees a displaced container as an event instead of a log line.
