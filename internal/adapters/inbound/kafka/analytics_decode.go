package kafka

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/IQVO/asrs-control/internal/errdesc"

	ce "github.com/cloudevents/sdk-go/v2/event"

	"github.com/IQVO/asrs-control/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// The CloudEvents entity segments of the projected types, as the outbox
// encoder writes them (apis/asyncapi.yaml): the storage job aggregate's three
// facts, the equipment unit's and the AS/RS's.
const (
	entityStorageJob    = "storagejob"
	entityEquipmentUnit = "equipmentunit"
	entityAsrs          = "asrs"
	entityPositionBlock = "positionblock"
)

// projectedKinds maps the FULL CloudEvents type of each projected event
// (ADR 0006) to its report.Kind. Every type this context publishes today is
// projected; a type a later wave adds is skipped until it is projected too.
func projectedKinds() map[string]report.Kind {
	return map[string]report.Kind{
		cloudevents.Type(entityStorageJob, string(report.KindContainerStored)):      report.KindContainerStored,
		cloudevents.Type(entityStorageJob, string(report.KindContainerPresented)):   report.KindContainerPresented,
		cloudevents.Type(entityStorageJob, string(report.KindJobFailed)):            report.KindJobFailed,
		cloudevents.Type(entityEquipmentUnit, string(report.KindUnitState)):         report.KindUnitState,
		cloudevents.Type(entityAsrs, string(report.KindCapacity)):                   report.KindCapacity,
		cloudevents.Type(entityPositionBlock, string(report.KindPositionBlocked)):   report.KindPositionBlocked,
		cloudevents.Type(entityPositionBlock, string(report.KindPositionUnblocked)): report.KindPositionUnblocked,
	}
}

// analyticsData is the union of the payload fields the projection reads,
// hand-mirrored from apis/asyncapi.yaml (never imported from the encoder).
// Everything else is ignored by design: the free-form `reference`, the scanned
// container id and the PLC timestamp never reach the analytical model. An
// absent timestamp stays zero.
type analyticsData struct {
	StorageJobID string `json:"storage_job_id"`
	AsrsID       string `json:"asrs_id"`
	ContainerID  string `json:"container_id"`
	PortID       string `json:"port_id"`

	StoredAt    time.Time `json:"stored_at"`
	PresentedAt time.Time `json:"presented_at"`
	FailedAt    time.Time `json:"failed_at"`
	ChangedAt   time.Time `json:"changed_at"`
	MeasuredAt  time.Time `json:"measured_at"`
	BlockedAt   time.Time `json:"blocked_at"`
	UnblockedAt time.Time `json:"unblocked_at"`

	BlockID string `json:"block_id"`

	ScanResult string `json:"scan_result"`
	JobKind    string `json:"job_kind"`
	Reason     string `json:"reason"`
	PLCReason  string `json:"plc_reason"`

	UnitID        string `json:"unit_id"`
	Aisle         int    `json:"aisle"`
	State         string `json:"state"`
	PreviousState string `json:"previous_state"`

	UnitsTotal     int `json:"units_total"`
	UnitsAvailable int `json:"units_available"`
	OpenJobs       int `json:"open_jobs"`
}

// toEvent decodes and validates a CloudEvent of a projected kind. Every error
// is deterministic: the same bytes can never pass.
func toEvent(kind report.Kind, evt ce.Event) (report.Event, error) {
	var d analyticsData
	if err := evt.DataAs(&d); err != nil {
		return report.Event{}, fmt.Errorf("decode %s %s data: %s", kind, evt.ID(), dataFault(evt))
	}
	if want := d.subject(kind); evt.Subject() == "" || evt.Subject() != want {
		return report.Event{}, fmt.Errorf("%s %s: the aggregate id does not match the subject", kind, evt.ID())
	}
	e := report.Event{
		Kind: kind, EventID: evt.ID(), At: evt.Time().UTC(), AsrsID: d.AsrsID, OccurredAt: d.instant(kind).UTC(),
		JobID: d.StorageJobID, ContainerID: d.ContainerID, PortID: d.PortID,
		ScanResult: d.ScanResult, JobKind: d.JobKind, Reason: d.Reason, PLCReason: d.PLCReason,
		UnitID: d.UnitID, Aisle: d.Aisle, State: d.State, PreviousState: d.PreviousState,
		UnitsTotal: d.UnitsTotal, UnitsAvailable: d.UnitsAvailable, OpenJobs: d.OpenJobs, BlockID: d.BlockID,
	}
	if err := e.Validate(); err != nil {
		return report.Event{}, err
	}
	return e, nil
}

// dataFault says why the data of evt does not decode. The SDK's DataAs error embeds the whole
// payload, so the bytes are decoded again and only the class and field are reported.
func dataFault(evt ce.Event) string {
	var d analyticsData
	err := json.Unmarshal(evt.Data(), &d)
	var syntax *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var ts *time.ParseError
	if errors.As(err, &syntax) || errors.As(err, &typ) || errors.As(err, &ts) {
		return errdesc.Describe(err)
	}
	return "invalid payload"
}

// subject is the aggregate id the fact's CloudEvents subject must carry: the
// storage job id, "<asrs_id>/<unit_id>" for a unit, the AS/RS id for capacity, the block id
// for a position block.
func (d analyticsData) subject(kind report.Kind) string {
	switch kind {
	case report.KindUnitState:
		return d.AsrsID + "/" + d.UnitID
	case report.KindPositionBlocked, report.KindPositionUnblocked:
		return d.BlockID
	case report.KindCapacity:
		return d.AsrsID
	default:
		return d.StorageJobID
	}
}

// instant is the business instant of a fact: stored_at, presented_at,
// failed_at, changed_at or measured_at.
func (d analyticsData) instant(kind report.Kind) time.Time {
	switch kind {
	case report.KindContainerStored:
		return d.StoredAt
	case report.KindContainerPresented:
		return d.PresentedAt
	case report.KindJobFailed:
		return d.FailedAt
	case report.KindUnitState:
		return d.ChangedAt
	case report.KindPositionBlocked:
		return d.BlockedAt
	case report.KindPositionUnblocked:
		return d.UnblockedAt
	default:
		return d.MeasuredAt
	}
}
