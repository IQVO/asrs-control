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
| `TestStorageMapModelProp` | `internal/domain/storagemap` | TestStorageMapModelProp drives one aisle's map with random reserve / complete / release / reshuffle / pickup calls over a small rack (single and double deep) and checks it against a plain-map model: a position is never both occupi |
| `TestStorageJobLifecycleProp` | `internal/domain/storagejob` | TestStorageJobLifecycleProp drives a job of a random kind through random telegram-level calls and checks it against the model: only the documented transitions happen, a refused call changes nothing, an ended job never changes agai |
| `TestReasonForPLCIsTotal` | `internal/domain/storagejob` | TestReasonForPLCIsTotal: every PLC reason code maps to a known job reason (an unknown code is an equipment fault, never an empty or invented reason), and the three position-mismatch codes map to STORAGE_MAP_MISMATCH. |
| `TestRehydrateStateRoundTrips` | `internal/domain/storagejob` | TestRehydrateStateRoundTrips: a job rebuilt from its State is the same job, and AssignSeq only counts the first time. |
| `TestJobConstructorsRefuseInvalidSpecs` | `internal/domain/storagejob` | TestJobConstructorsRefuseInvalidSpecs: every constructor refuses a spec without its required ids / acceptance time with ErrInvalidJob, and accepts the valid one. |
| `TestChangedPublishesExactlyOnChangeProp` | `internal/domain/capacity` | TestChangedPublishesExactlyOnChangeProp: a capacity fact is published when the snapshot is not known yet or differs from the previous one, never when it is identical, and what is published is the new snapshot at the given instant. |
| `TestUnitModelProp` | `internal/domain/equipment` | TestUnitModelProp: one job at a time (invariant 3), only the job's own id releases it, a UNIT_STATE event is raised exactly when the state changes, and a unit rebuilt from its snapshot is the same unit. |

## Not covered, and why

- Aggregates and consumers not listed above have example and BDD tests only; they are the next targets.
- Projector replay and database-backed behaviour: integration tests (testcontainers) cover them.

## Findings

- Fixed (pure bug fix, kit): `decodeStrict` (a2a skills.go) and `decodeJSON` (http response.go) used `dec.More()` to reject trailing data; it is false before a closing bracket, so a body like `{}}` was accepted. The second token must now be EOF (the fuzz targets seed `{}}` and `{}]`).
- Observation 1 (contract, NOT changed): `storagemap.ReserveRetrieve` accepts a back-position container while a store job holds a reservation on the front position of the same slot, but `Rehydrate` then refuses that state (`checkConsistent`: 'is reserved before a reserved or leaving back' -> `ErrCorruptSnapshot`). Through the use case, `RequestRetrieve` for that container returns the 'snapshot is inconsistent with the layout' error instead of a business answer (repro: tiny layout, store A and B to DONE, store C left in flight, then retrieve the container behind C's reserved front). Either `ReserveRetrieve` should answer `ErrContainerBusy` for that case or `checkConsistent` should accept it; the owner decides. The storage map model test's generator skips exactly that action (`reserveRetrieve`, back container, front reserved) and asserts everything else, including that every other reachable state round-trips Snapshot -> Rehydrate.
- Observation 2: the analytics consumer retries any non-deterministic projection failure forever by design (ADR 0006), so `FuzzAnalyticsConsumer*` use never-failing fakes and allow only a nil outcome; no retryable error is allowed because none can occur with those fakes.
- Observation 3 (equivalent mutant, no action): in `storagemap.assignable`, dropping the `moving[c]` half of the D2 check is not observable, because a reshuffle only ever moves a front container, so a back container is never 'moving'.
- Observation 4: `storagemap.Blocker` does not check `Contains`: asked about a depth-2 position of a single-deep rack it answers the front container. Not reachable from the use cases (positions come from the layout), so the model test only asks about depth-2 positions in a double-deep rack.
