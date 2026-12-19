# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzSkillRequest` | `internal/adapters/inbound/a2a` | FuzzSkillRequest: any first-part JSON (a data part or a text part) is answered, never raised: the answer is exactly one of a result or a 400 problem (with never-failing reads there is no 404 or 500), a result never carries a rack  |
| `FuzzParseCursor` | `internal/adapters/inbound/mcp` | FuzzParseCursor: any cursor either parses to a positive sequence number whose canonical decimal form parses back to the same number, or is refused as invalid-parameter; the empty cursor is the newest page (0). It never panics. |
| `FuzzDecodeJSONAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/http` | FuzzDecodeJSONAcceptsOnlyOneJSONValue: any request body either decodes or is rejected; an accepted body is exactly one JSON value (trailing data, including a stray closing bracket, is never accepted). |
| `FuzzAnalyticsConsumerHandleEventData` | `internal/adapters/inbound/kafka` | FuzzAnalyticsConsumerHandleEventData: a well-formed CloudEvents envelope around ANY data payload never panics the analytics consumer and never makes it return an error when the projection and the dead-letter topic never fail (a po |
| `FuzzAnalyticsConsumerHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzAnalyticsConsumerHandleRawMessage: any bytes at all on the topic never panic the analytics consumer and never make it return an error (a non-CloudEvent is logged and skipped), and nothing that is not a valid CloudEvent reaches |
| `FuzzTelegramDecode` | `internal/adapters/telegram` | FuzzTelegramDecode: any bytes on the PLC's up topic are decoded without panicking; a telegram that decodes has an id and a known type, re-encodes, and its encoding is a fixed point (Encode(Decode(Encode(x))) == Encode(x)); a refus |
| `FuzzAisleOfUnitNeverPanics` | `internal/domain/layout` | FuzzAisleOfUnitNeverPanics: any telegram unit id either parses to an aisle of the layout or is refused, and the canonical id of the parsed aisle parses back to the same aisle. |
| `FuzzLayoutValidateNeverPanics` | `internal/domain/layout` | FuzzLayoutValidateNeverPanics: any layout, however broken, is validated without panicking; an accepted one has positive dimensions and bounded ids. |
| `FuzzParseState` | `internal/domain/equipment` | FuzzParseState: any string is parsed without panicking; only IDLE, EXECUTE and HELD are accepted (protocol v1) and everything else wraps ErrUnknownState. |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestTelegramEncodeDecodeRoundTripProp` | `internal/adapters/telegram` | TestTelegramEncodeDecodeRoundTripProp: every valid telegram of every type survives Encode -> Decode field for field, with the timestamp at millisecond UTC precision (the wire form of the protocol), and Encode is deterministic. |
| `TestListJobsPagingProp` | `internal/application/usecases` | TestListJobsPagingProp: walking the keyset cursor (NextBeforeSeq) with any page size and any status filter visits every matching external job exactly once, newest first, with full pages until the last one; the cursor is the last j |
| `TestNextDecisionProp` | `internal/domain/scheduling` | TestNextDecisionProp: for any aisle state, Next is a pure function that obeys the scheduling rules (ADR 0002): a busy or HELD unit does nothing; only a QUEUED open job is ever picked; a queued reshuffle goes before everything; a r |
| `TestLayoutGeometryProp` | `internal/domain/layout` | TestLayoutGeometryProp: for any valid layout, AislePositions lists exactly PositionsPerAisle distinct positions, all of that aisle, all Contained, front before back, and TotalPositions is aisles times that; a position just outside |
| `TestLayoutCostIsMonotonicProp` | `internal/domain/layout` | TestLayoutCostIsMonotonicProp: travel cost never decreases with the level or the slot (weights are non-negative). |
| `TestUnitIDRoundTripProp` | `internal/domain/layout` | TestUnitIDRoundTripProp: AisleOfUnit(UnitID(a)) == a for every aisle of the layout; one past the last aisle is refused. |
| `TestValidateRefusesBrokenLayoutsProp` | `internal/domain/layout` | TestValidateRefusesBrokenLayoutsProp: breaking any one rule of a valid layout is refused with ErrInvalidLayout. |
| `TestStorageMapModelProp` (+`Coverage`) | `internal/domain/storagemap` | Model-based (wave 2, replaces wave 1's): reserve / complete / release of stores, retrieves and reshuffles, pickup, Block / Release, per-position observe, legal and illegal, against a plain-map model; the exact position the assignment order predicts (preferred depth, cost, lower level, lower slot; three cost weightings incl. ties) under D1/D2 and the blocks; every refusal's error; Free(), Blocks(), the whole Snapshot, and Snapshot -> Rehydrate. Explicit 5-80 step loop (see below). |
| `TestStorageJobModelProp` (+`Coverage`) | `internal/domain/storagejob` | Model-based (wave 2, replaces `TestStorageJobLifecycleProp`): one job of each kind side by side, every command legal and illegal; the whole `State()` and every getter against the lifecycle table; every event field for field (`reflect.DeepEqual`); refusals publish nothing; `Rehydrate(State())` round-trips. |
| `TestReasonForPLCIsTotalProp` | `internal/domain/storagejob` | TestReasonForPLCIsTotalProp: every PLC reason code maps to a known job reason (an unknown code is an equipment fault, never an empty or invented reason), and the three position-mismatch codes map to STORAGE_MAP_MISMATCH. |
| `TestRehydrateStateRoundTripsProp` | `internal/domain/storagejob` | TestRehydrateStateRoundTripsProp: a job rebuilt from its State is the same job, and AssignSeq only counts the first time. |
| `TestJobConstructorsRefuseInvalidSpecsProp` | `internal/domain/storagejob` | TestJobConstructorsRefuseInvalidSpecsProp: every constructor refuses a spec without its required ids / acceptance time with ErrInvalidJob, and accepts the valid one. |
| `TestChangedPublishesExactlyOnChangeProp` | `internal/domain/capacity` | TestChangedPublishesExactlyOnChangeProp: a capacity fact is published when the snapshot is not known yet or differs from the previous one, never when it is identical, and what is published is the new snapshot at the given instant. |
| `TestUnitModelProp` (+`Coverage`) | `internal/domain/equipment` | Model-based (wave 2 upgrade): Assign / Release / Report legal and illegal; the full getter view and `Snapshot` (incl. `Since`) against the model; `EquipmentStateChanged` field for field, none for a repeated state; `Rehydrate(Snapshot())` round-trips. |
| `TestServiceModelProp` (+`Coverage`) | `internal/application/usecases` | Model-based, application layer: REST commands, PLC ACK / refusal / expiry and up telegrams over the memory adapters; refusal or accepted job, exact PLC commands, every CloudEvent (type, subject, count, checked data) decoded through the production sink, jobs, map and unit; a retransmitted PLC telegram id gets its first ACK and changes nothing. |
| `TestIdempotencyKeyModelProp` (+`Coverage`) | `internal/adapters/inbound/http` | Model-based: the Idempotency-Key middleware over the real router: replay byte for byte with `Idempotency-Replayed: true` and no new event or command, 409 for a key reused with another request, a 2xx / FINAL answer stored, a RETRYABLE one released; key rows equal the model. |
| `TestProjectionReplayProp` | `internal/adapters/outbound/analyticsstore` | Class C replay: the analytics projection is a function of the set of facts: any order plus redeliveries under the same CloudEvents id (answered "not applied") gives the same reports and freshness. |

## Not covered, and why

- Position blocks in the analytics projection (a release must follow its block, so order matters there) are covered by the store contract, not by the replay property.
- The application model uses a single-deep one-aisle layout: reshuffles, PositionBlocks and port displacement are covered by the domain models and the use-case example tests, not by `TestServiceModelProp`.
- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.

## Model-based coverage

Wave 2 (fleet rule: model-based test for every stateful aggregate, mutation on PRs). Classes: A stateful aggregate
(model-based test), B pure policy / value object (Hughes properties), C projection (replay), D decoder (fuzz), E nothing.

| Package | Class | Test | Notes |
|---|---|---|---|
| `internal/domain/equipment` | A (EquipmentUnit) + D (`ParseState`) | `TestUnitModelProp` + `Coverage`, `FuzzParseState` | wave-1 model upgraded: full view incl. `Since`, field-for-field event, coverage twin |
| `internal/domain/storagejob` | A (StorageJob) | `TestStorageJobModelProp` + `Coverage`; B props renamed `*Prop` | rewritten: all three kinds per run, whole `State()` and events compared, illegal commands of every status |
| `internal/domain/storagemap` | A (StorageMap) | `TestStorageMapModelProp` + `Coverage` | rewritten: exact assignment, blocks, unknown ports, wrong-job releases, observe, coverage twin |
| `internal/domain/capacity` | B (`Changed`) | `TestChangedPublishesExactlyOnChangeProp` | wave 1, kept |
| `internal/domain/layout` | B + D | `TestLayout*Prop`, `TestUnitIDRoundTripProp`, `TestValidateRefusesBrokenLayoutsProp`, `FuzzAisleOfUnitNeverPanics`, `FuzzLayoutValidateNeverPanics` | wave 1, kept |
| `internal/domain/scheduling` | B (`Next`, pure) | `TestNextDecisionProp` | wave 1, kept |
| `internal/application/usecases` | application service | `TestServiceModelProp` + `Coverage` | new |
| `internal/adapters/inbound/http` (Idempotency-Key) | application idempotency | `TestIdempotencyKeyModelProp` + `Coverage` | new |
| `internal/adapters/outbound/analyticsstore` | C (analytics projection) | `TestProjectionReplayProp` | new |

How the models are built (STANDARD section 2): each model is plain maps / fields / the status enum with its own clock and
cost formula, never the aggregate's code; identity fields are the constructor's literal arguments. Every command has an
action, illegal ones included (`errors.Is` on the documented error; the state check after every step proves a refusal
changed nothing, and refused calls must return no events). The invariant step compares the whole persisted state
(`State()`, `Snapshot()`) with the model and round-trips it through `Rehydrate`.

Generator coverage: every model has a `...PropCoverage` twin that runs the same harness at rapid's default 100 checks (what
`go test` and gremlins run) and fails unless every action ran and every listed state / outcome / refusal was reached. Each
twin was run 300-1000 times in a row with zero misses before pushing. To get there:

- `storagejob`: one job of each kind runs side by side (each action picks one), a 0-4 step warm-up through the checked
  commands, and an `advance` action (weight 4) that runs a legal next command.
- `storagemap` and the service model use an explicit 5-80 step loop with a weighted menu instead of `t.Repeat`: a uniform
  draw over 14 (12) commands in rapid's ~30 steps rarely fills the aisle, completes a reshuffle or makes a retrieve wait for
  its port. `advance` (weight 8) and, for the map, `reshuffleJourney` (weight 2) run real next commands with the same
  postconditions; every other command stays in the menu.
- `TestServiceModelPropCoverage` aggregates three runs of 100 checks: one run missed one of its ~40 outcomes in about 7%
  of repetitions, three runs never did in 500 repetitions.

Hand mutations (each new property failed and shrank, then reverted; run through `go test -overlay`, the tree untouched):
16 domain mutants (equipment 3, storagejob 5, storagemap 8: dropped guards, D2 rule, slow preference, block id
uniqueness, Blocks order, free count term, retrieve hold not cleared, empty-container pickup), 11 application / adapter
mutants (telegram replay re-applied, port-held check, refused CANCEL not reverted, held unit fails with the wrong reason,
retrieve accepted while held, expiry of an acknowledged command, last event dropped, RETRYABLE refusal stored, replay
header, key-reuse check, FINAL refusal not stored) and 3 projection mutants (dedupe removed, capacity / unit samples keyed
so the last one wins): all 30 killed.

Findings of wave 2: none. Every reachable state round-trips; the service model agreed with the implementation on the first
run. Observation 1 (below) was open then; it is fixed in the `fix/asrs-reserve-retrieve-consistency` PR.

## Findings

- Fixed (pure bug fix, kit): `decodeStrict` (a2a skills.go) and `decodeJSON` (http response.go) used `dec.More()` to reject trailing data; it is false before a closing bracket, so a body like `{}}` was accepted. The second token must now be EOF (the fuzz targets seed `{}}` and `{}]`).
- Observation 1 (fixed in the `fix/asrs-reserve-retrieve-consistency` PR): `storagemap.ReserveRetrieve` accepted a back-position container while a store job (or a reshuffle) held a reservation on the front position of the same slot, but `Rehydrate` refused that state (`checkConsistent`: 'is reserved before a reserved or leaving back' -> `ErrCorruptSnapshot`), so `RequestRetrieve` answered the 'snapshot is inconsistent with the layout' error instead of a business answer. `ReserveRetrieve` now answers `ErrContainerBusy` (use case `ErrContainerBusy`, 422 `container-busy`, RETRYABLE) for that case: D2 already never reserves a front before a leaving back, and this is the same rule the other way round. `checkConsistent` is unchanged. The map model no longer skips the action: it expects `ErrContainerBusy` there, and every state a command can produce round-trips Snapshot -> Rehydrate. Regressions: `TestReserveRetrieveRefusesABackContainerBehindAReservedFront`, `TestReserveRetrieveRefusesABackContainerBehindAReshuffleDestination`, `TestRetrieveBehindAReservedFrontIsBusyAndTheAisleStaysLoadable`.
- Observation 2: the analytics consumer retries any non-deterministic projection failure forever by design (ADR 0006), so `FuzzAnalyticsConsumer*` use never-failing fakes and allow only a nil outcome; no retryable error is allowed because none can occur with those fakes.
- Observation 3 (equivalent mutant, no action): in `storagemap.assignable`, dropping the `moving[c]` half of the D2 check is not observable, because a reshuffle only ever moves a front container, so a back container is never 'moving'.
- Observation 4: `storagemap.Blocker` does not check `Contains`: asked about a depth-2 position of a single-deep rack it answers the front container. Not reachable from the use cases (positions come from the layout), so the model test only asks about depth-2 positions in a double-deep rack.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
