# 7. A mismatched rack position is blocked; a displaced container at a port is a fact

Status: Accepted (2026-12-13). Supersedes the last "Known limits" bullet of ADR 0002 (a JOB_FAILED for
POSITION_OCCUPIED / CONTAINER_NOT_AT_POSITION means the map disagrees with the rack; the position is not
quarantined). Adds three published event types (`storagejob.ContainerDisplacedAtPort`,
`positionblock.StoragePositionBlocked`, `positionblock.StoragePositionUnblocked`), two REST routes, one read-only
MCP tool and two metrics. Invariant 6 is unchanged. No telegram change; one analytical migration (0002
position_block_facts). Implemented on `develop` (status updated 2026-12-18 from Proposed; see commit 8c8bade).

## Context

When the PLC and the StorageMap disagree about a rack position, the job fails `STORAGE_MAP_MISMATCH` and nothing
else happens: the next store may be assigned the same position and fail the same way, and a retrieve of a container
recorded there is re-dispatched to the same answer. Separately, a retrieve whose JOB_DONE puts its container on an
output port that the map still holds another container on (that pickup was never confirmed) only logged a WARN. The
scheduler already waits for a free port, so that branch is reached only when map and PLC already disagree.

An operator must be able to see a block and release it, but invariant 6 (ADR 0001, seam decision 2) forbids any
rack position in REST or in events.

## Decision

1. **A PositionBlock entity.** A JOB_FAILED whose PLC reason maps to `STORAGE_MAP_MISMATCH` (`POSITION_OCCUPIED`,
   `CONTAINER_NOT_AT_POSITION`, `POSITION_BLOCKED`), or a JOB_DONE the map cannot apply, blocks the position the
   mismatch is about, chosen from the job kind and the PLC reason. This follows the PLC's precheck order: a target
   that holds a container is `POSITION_OCCUPIED`, a source without the container is `CONTAINER_NOT_AT_POSITION`, and
   a back position whose front is occupied is `POSITION_BLOCKED`:

   | Job | `POSITION_OCCUPIED` | `CONTAINER_NOT_AT_POSITION` | `POSITION_BLOCKED` | JOB_DONE not applicable |
   | --- | --- | --- | --- | --- |
   | store | target | n/a | the target's front | target |
   | retrieve | n/a | source | the source's front | source |
   | reshuffle (MOVE) | target | source | the front of the source or target the map has empty (else the target) | source |

   The block is an entity of the StorageMap aggregate: `{id (opaque, minted by the IDs port), storage_job_id, reason,
   blocked_at}` mapped to the internal position (`JOB_DONE_NOT_APPLICABLE` when the map refused a JOB_DONE). It is
   addressed **only by its id and the storage job that found it**; no coordinate ever leaves the context
   (invariant 6).
2. **Storage: the map snapshot, not a table.** The blocks are persisted in the aisle's JSONB snapshot (`blocked`:
   position + id + job + reason + time). The block and the position it takes out of use must change together under
   the aisle's row lock, which every assignment already takes. A separate `position_blocks` table would be a second
   source of truth for "is this position usable" that the scheduler would have to join under the same lock. JSONB
   carries the ids cleanly, and a row written before this decodes to no blocks, so there is no migration. A released
   block leaves the snapshot. Its history outlives the Kafka retention: cmd/asrs-projector folds the two
   positionblock facts into `position_block_facts` (analytical migration 0002: block id, AS/RS, storage job,
   reason, blocked and released instants; no position, and not who released it, which is free text).
   Rehydrate refuses a block outside the layout, an incomplete block or two positions under one id.
3. **A blocked position is out of use.** It is never assigned, nor is the back position behind a blocked front
   (the shuttle reaches the back through the front). It no longer counts in `positions_free`, and neither does an
   empty back behind a blocked front; the changed count leaves on the existing `AsrsCapacityChanged` in the same unit
   of work. A queued retrieve whose container sits **on** a blocked position fails `STORAGE_MAP_MISMATCH` at dispatch
   instead of being sent again: that location is in doubt. A retrieve whose container sits **behind** a blocked front
   stays QUEUED as unreachable: that location is not in doubt. It holds its output port, so later retrieves to the
   port keep their order (invariant 4), and it is dispatched in the unit of work that releases the block.
   The map's record of the position (a container, if any) is kept as it is: the block records doubt, not a new truth.
4. **Facts.** `StoragePositionBlocked {block_id, asrs_id, storage_job_id, reason, blocked_at}` and
   `StoragePositionUnblocked {block_id, asrs_id, unblocked_at, unblocked_by?}` (type prefix
   `com.warehouse.wes.asrs-control.positionblock.`, subject and key = `block_id`) go through the outbox in the unit
   of work of the block / release, on both topics. exception-management consumes both: a block opens an operator case
   and its release resolves it.
5. **Operator surface.** `GET /asrs/{asrsId}/position-blocks` lists the blocks (oldest first,
   `x-pagination-exempt: view`: bounded by the layout's positions). `POST
   /asrs/{asrsId}/position-blocks/{blockId}/releases` (`Idempotency-Key`, optional body `{released_by}`) releases one;
   an unknown or already released block is `404 position-block-not-found` (FINAL). The read-only MCP tool
   `list_position_blocks` has the same fields. There is no MCP or A2A write (ADR 0005). An operator finds the
   physical slot on the equipment HMI by the storage job id.
6. **The PLC stays the physical truth at a port.** `CompleteRetrieve` still replaces the unconfirmed container on the
   port. The use case raises `ContainerDisplacedAtPort {asrs_id, port_id, displaced_container_id, by_job_id,
   by_container_id, displaced_at}` (subject and key = `by_job_id`) and, after commit, counts
   `asrs_control.port.displaced` by `asrs_id` and `port_id`.

## Rejected

- Amending invariant 6 to publish blocked coordinates: it leaks the rack layout to every consumer.
- Unblocking by hand in the database: an operator would need database access.

## Consequences

- A disagreement costs one position until an operator releases it, instead of one failed job per new assignment.
- `positions_free` may now fall with no job in flight; material-flow-control reads it as capacity (no contract change).
- To find the physical slot, the operator has one extra lookup: the storage job id on the equipment HMI.
- The operator sees a displaced container as an event and a metric instead of a log line.
- A retrieve that fails `STORAGE_MAP_MISMATCH` because its container sits on a blocked position makes
  material-flow-control open a container-track clarification for that order (no re-plan).
- A retrieve behind a blocked front does not time out: its output port stalls in order (invariant 4, ADR 0002
  decision 5) until the block is released or the waiting retrieve is cancelled (`POST
  /asrs/{asrsId}/storage-jobs/{storageJobId}/cancellation` ends a QUEUED retrieve at once and frees the port). The stall
  is visible: the gauge `asrs_control.port.waiting_on_block{asrs_id,port_id}` is 1 while it lasts (set from every
  scheduling pass, so it cannot drift) and the first pass logs one WARN with the AS/RS, the port and the block id. The
  runbook ("An output port stalls behind a position block") gives both ways out.
