package report

import (
	"errors"
	"fmt"
	"slices"
)

// The vocabularies and rules of ADR 0006. They are functions, not package
// variables or constants, so the vocabularies cannot be mutated by a caller and
// mutation testing reaches them.

// UnrecognisedValue is what a code outside its vocabulary is stored as: the
// read side keeps a bounded, code-only vocabulary, so a value added later is
// counted, never dropped and never stored verbatim.
func UnrecognisedValue() string { return "UNRECOGNISED" }

// HeldState is the only unit state that is downtime (FEM 9.222 tA): the PLC
// holds the unit. IDLE and EXECUTE are service.
func HeldState() string { return "HELD" }

// FailureReasons is the StorageJobFailed reason enum of the asyncapi.
func FailureReasons() []string {
	return []string{"CANCELLED", "EQUIPMENT_FAULT", "EQUIPMENT_UNREACHABLE", "COMMAND_REFUSED", "CONTAINER_NOT_AT_PORT",
		"STORAGE_MAP_MISMATCH", "PORT_OCCUPIED", "RESHUFFLE_FAILED", "NO_RESHUFFLE_POSITION"}
}

// MaxFailureKinds bounds the by-reason breakdown of one day: at most this many
// reasons are listed, the rest is folded into one remainder count.
func MaxFailureKinds() int { return 5 }

func normalize(v string, vocabulary ...string) string {
	if slices.Contains(vocabulary, v) {
		return v
	}
	return UnrecognisedValue()
}

// NormalizeReason is reason when it is in FailureReasons, else UnrecognisedValue.
func NormalizeReason(reason string) string { return normalize(reason, FailureReasons()...) }

// NormalizeState is state when it is IDLE, EXECUTE or HELD (the PLC protocol v1
// states), else UnrecognisedValue.
func NormalizeState(state string) string { return normalize(state, "IDLE", "EXECUTE", "HELD") }

// NormalizeScan is the scan result when it is READ, NO_READ or MISMATCH, else
// UnrecognisedValue.
func NormalizeScan(scan string) string { return normalize(scan, "READ", "NO_READ", "MISMATCH") }

// NormalizeJobKind is the job kind when it is STORE or RETRIEVE, else
// UnrecognisedValue.
func NormalizeJobKind(kind string) string { return normalize(kind, "STORE", "RETRIEVE") }

// NotYetKPI is a KPI the report names but cannot compute from the facts
// published today, and what it needs.
type NotYetKPI struct {
	KPI   string
	Needs string
}

// NotYet lists the documented nulls of the AS/RS report (the KPI definitions
// page, docs/docs/operations/wcs-kpi-definitions.md). They are null on the wire, never a
// proxy or a guess.
func NotYet() []NotYetKPI {
	return []NotYetKPI{
		{KPI: "port_utilisation", Needs: "storagejob.PortReleased (not published yet: the PLC reports no container removal; ADR 0007)"},
		{KPI: "downtime_sub_periods", Needs: "the WF-2 alarm lifecycle (raised, acknowledged, recovery started, cleared) to split FEM 9.222 tA into tA1..tA4"},
	}
}

// ErrInvalidEvent marks a fact that can never be projected: a required field is
// missing. It is deterministic, so the projector dead-letters it.
var ErrInvalidEvent = errors.New("report: invalid analytics event")

// Validate checks the fields every fact needs and the fields its Kind needs.
func (e Event) Validate() error {
	missing := firstMissing(
		required{"id", e.EventID != ""},
		required{"time", !e.At.IsZero()},
		required{"asrs_id", e.AsrsID != ""},
		required{"the business instant", !e.OccurredAt.IsZero()},
	)
	if missing == "" {
		missing = e.kindMissing()
	}
	if missing != "" {
		return fmt.Errorf("%w: %s %s: %s is required", ErrInvalidEvent, e.Kind, e.EventID, missing)
	}
	return nil
}

// kindMissing names the first missing or inconsistent field of the Kind's own
// payload, or rejects a Kind the projection does not know.
func (e Event) kindMissing() string {
	switch e.Kind {
	case KindContainerStored:
		return firstMissing(required{"storage_job_id", e.JobID != ""}, required{"container_id", e.ContainerID != ""}, required{"port_id", e.PortID != ""})
	case KindContainerPresented:
		return firstMissing(required{"storage_job_id", e.JobID != ""}, required{"container_id", e.ContainerID != ""},
			required{"port_id", e.PortID != ""}, required{"scan_result", e.ScanResult != ""})
	case KindJobFailed:
		return firstMissing(required{"storage_job_id", e.JobID != ""}, required{"job_kind", e.JobKind != ""}, required{"reason", e.Reason != ""})
	case KindUnitState:
		return firstMissing(required{"unit_id", e.UnitID != ""}, required{"state", e.State != ""})
	case KindCapacity:
		return firstMissing(
			required{"a consistent unit count", e.UnitsTotal >= 0 && e.UnitsAvailable >= 0 && e.UnitsAvailable <= e.UnitsTotal},
			required{"open_jobs", e.OpenJobs >= 0},
		)
	case KindPositionBlocked:
		return firstMissing(required{"block_id", e.BlockID != ""}, required{"storage_job_id", e.JobID != ""}, required{"reason", e.Reason != ""})
	case KindPositionUnblocked:
		return firstMissing(required{"block_id", e.BlockID != ""})
	default:
		return "a known kind"
	}
}

// required is one field check: name and whether it is present.
type required struct {
	name    string
	present bool
}

// firstMissing names the first absent field, or "" when every one is present.
func firstMissing(fields ...required) string {
	for _, f := range fields {
		if !f.present {
			return f.name
		}
	}
	return ""
}
