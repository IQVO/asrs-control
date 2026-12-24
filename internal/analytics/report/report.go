// Package report is the self-contained read-model region of the analytics read
// side (ADR 0006): the facts the projector folds in, the shape of the AS/RS
// performance report, the KPI rules (FEM 9.222 availability, MTTR/MTBF,
// throughput, the bounded failure-reason breakdown), the date-range rules, the
// freshness lag, and the writer/reader ports the analytical store implements.
// It imports no other internal package (arch test): the vocabulary below is
// hand-mirrored from apis/asyncapi.yaml, never imported from the domain, so the
// OLTP model can never leak into the projection.
package report

import (
	"context"
	"errors"
	"time"
)

// Kind is which of the five published facts an Event came from. The names are
// the CloudEvents event names (the last segment of `type`).
type Kind string

// The facts of warehouse.asrs-control.analytics the projection folds in.
const (
	KindContainerStored    Kind = "ContainerStored"
	KindContainerPresented Kind = "ContainerPresentedAtPort"
	KindJobFailed          Kind = "StorageJobFailed"
	KindUnitState          Kind = "EquipmentStateChanged"
	KindCapacity           Kind = "AsrsCapacityChanged"
	KindPositionBlocked    Kind = "StoragePositionBlocked"
	KindPositionUnblocked  Kind = "StoragePositionUnblocked"
)

// Kinds lists the projected kinds in the order the asyncapi publishes them.
func Kinds() []Kind {
	return []Kind{KindContainerStored, KindContainerPresented, KindJobFailed, KindUnitState, KindCapacity,
		KindPositionBlocked, KindPositionUnblocked}
}

// Event is one decoded analytics fact ready to project: the union of the five
// payloads, of which only the fields of its Kind are set. It carries ids,
// codes, counts and instants only: never the free-form `reference`, the
// scanned container id or the PLC timestamp.
type Event struct {
	Kind    Kind
	EventID string    // CloudEvents id: the idempotency key
	At      time.Time // CloudEvents time: when asrs-control raised it (freshness)

	AsrsID string
	// OccurredAt is the business instant: stored_at, presented_at, failed_at,
	// changed_at or measured_at. The reports bucket days on it.
	OccurredAt time.Time

	JobID       string // storage_job_id
	ContainerID string
	PortID      string

	ScanResult string // ContainerPresentedAtPort: READ | NO_READ | MISMATCH
	JobKind    string // StorageJobFailed: STORE | RETRIEVE
	Reason     string // StorageJobFailed
	PLCReason  string // StorageJobFailed: the PLC's bare code, when there is one

	UnitID        string // EquipmentStateChanged
	Aisle         int
	State         string
	PreviousState string

	UnitsTotal     int // AsrsCapacityChanged
	UnitsAvailable int
	OpenJobs       int

	BlockID string // StoragePositionBlocked, StoragePositionUnblocked (JobID and Reason as for a failure)
}

// Projection is the WRITER port: Apply records the event id and projects the
// fact in ONE transaction. applied is false when the id was already recorded
// (a replay): nothing changed. An error wrapping ErrRejected is deterministic
// (the store can never accept this event: retry is pointless); any other error
// is transient and the same event may be retried.
type Projection interface {
	Apply(ctx context.Context, e Event) (applied bool, err error)
}

// ErrRejected marks an event the analytical store deterministically refuses
// (a data-exception or integrity-violation class error).
var ErrRejected = errors.New("report: event rejected by the analytical store")

// Query is what every Reader method answers for: the half-open instant range
// [From, To) of the business instants, optionally of one AS/RS.
type Query struct {
	Range
	AsrsID string // "" = every AS/RS
}

// PortDay is the containers stored and presented through one port on one UTC
// day.
type PortDay struct {
	AsrsID    string
	Day       time.Time
	PortID    string
	Stored    int
	Presented int
}

// FailureDay is the failed storage jobs of one reason on one UTC day.
type FailureDay struct {
	AsrsID string
	Day    time.Time
	Reason string
	Count  int
}

// UnitChange is one EquipmentStateChanged fact reduced to what availability
// needs.
type UnitChange struct {
	AsrsID string
	UnitID string
	State  string
	At     time.Time
}

// CapacitySample is one AsrsCapacityChanged fact reduced to what availability
// needs.
type CapacitySample struct {
	AsrsID     string
	At         time.Time
	UnitsTotal int
	OpenJobs   int
}

// Reader is the READER port. Results are never nil. UnitStates and Capacity
// answer the facts inside the range PLUS, per unit (resp. per AS/RS), the
// newest fact before it (the carry-in): without it a fault that began the day
// before would be invisible.
type Reader interface {
	Throughput(ctx context.Context, q Query) ([]PortDay, error)
	Failures(ctx context.Context, q Query) ([]FailureDay, error)
	UnitStates(ctx context.Context, q Query) ([]UnitChange, error)
	Capacity(ctx context.Context, q Query) ([]CapacitySample, error)
	// LastEventAt is the CloudEvents time of the newest event the projection
	// applied (nil while it applied none): the basis of the freshness lag.
	LastEventAt(ctx context.Context) (*time.Time, error)
}

// PositionBlockRow is one PositionBlock's history (ADR 0007): when it was raised, by which
// storage job and PLC reason, and when it was released (nil while it is open). No rack position
// and no free text (who released it is not projected).
type PositionBlockRow struct {
	BlockID, AsrsID, StorageJobID, Reason string
	BlockedAt                             time.Time
	UnblockedAt                           *time.Time
}

// BlockHistory reads the position-block history of one AS/RS, oldest block first. It outlives
// the Kafka retention of the two positionblock facts.
type BlockHistory interface {
	PositionBlocks(ctx context.Context, asrsID string) ([]PositionBlockRow, error)
}
