package report_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

var t0 = time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)

func valid(kind report.Kind) report.Event {
	e := report.Event{Kind: kind, EventID: "e1", At: t0, OccurredAt: t0, AsrsID: "ASRS1"}
	switch kind {
	case report.KindContainerStored:
		e.JobID, e.ContainerID, e.PortID = "sj-1", "C-1", "IN1"
	case report.KindContainerPresented:
		e.JobID, e.ContainerID, e.PortID, e.ScanResult = "sj-1", "C-1", "OUT1", "READ"
	case report.KindJobFailed:
		e.JobID, e.JobKind, e.Reason = "sj-1", "RETRIEVE", "EQUIPMENT_FAULT"
	case report.KindUnitState:
		e.UnitID, e.State = "A1", "HELD"
	case report.KindCapacity:
		e.UnitsTotal, e.UnitsAvailable, e.OpenJobs = 4, 3, 2
	case report.KindPositionBlocked:
		e.BlockID, e.JobID, e.Reason = "blk-1", "sj-1", "POSITION_OCCUPIED"
	case report.KindPositionUnblocked:
		e.BlockID = "blk-1"
	}
	return e
}

func TestKindsListsTheFiveProjectedFacts(t *testing.T) {
	want := []report.Kind{"ContainerStored", "ContainerPresentedAtPort", "StorageJobFailed", "EquipmentStateChanged", "AsrsCapacityChanged",
		"StoragePositionBlocked", "StoragePositionUnblocked"}
	if got := report.Kinds(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Kinds() = %v, want %v", got, want)
	}
}

func TestEveryKindValidatesWhenComplete(t *testing.T) {
	for _, k := range report.Kinds() {
		if err := valid(k).Validate(); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
}

func TestValidateNamesTheFirstMissingField(t *testing.T) {
	cases := []struct {
		name string
		kind report.Kind
		mut  func(*report.Event)
	}{
		{"id", report.KindContainerStored, func(e *report.Event) { e.EventID = "" }},
		{"time", report.KindContainerStored, func(e *report.Event) { e.At = time.Time{} }},
		{"asrs_id", report.KindContainerStored, func(e *report.Event) { e.AsrsID = "" }},
		{"the business instant", report.KindContainerStored, func(e *report.Event) { e.OccurredAt = time.Time{} }},
		{"storage_job_id", report.KindContainerStored, func(e *report.Event) { e.JobID = "" }},
		{"container_id", report.KindContainerStored, func(e *report.Event) { e.ContainerID = "" }},
		{"port_id", report.KindContainerStored, func(e *report.Event) { e.PortID = "" }},
		{"storage_job_id", report.KindContainerPresented, func(e *report.Event) { e.JobID = "" }},
		{"container_id", report.KindContainerPresented, func(e *report.Event) { e.ContainerID = "" }},
		{"port_id", report.KindContainerPresented, func(e *report.Event) { e.PortID = "" }},
		{"scan_result", report.KindContainerPresented, func(e *report.Event) { e.ScanResult = "" }},
		{"storage_job_id", report.KindJobFailed, func(e *report.Event) { e.JobID = "" }},
		{"job_kind", report.KindJobFailed, func(e *report.Event) { e.JobKind = "" }},
		{"reason", report.KindJobFailed, func(e *report.Event) { e.Reason = "" }},
		{"unit_id", report.KindUnitState, func(e *report.Event) { e.UnitID = "" }},
		{"state", report.KindUnitState, func(e *report.Event) { e.State = "" }},
		{"a consistent unit count", report.KindCapacity, func(e *report.Event) { e.UnitsAvailable = e.UnitsTotal + 1 }},
		{"a consistent unit count", report.KindCapacity, func(e *report.Event) { e.UnitsTotal = -1 }},
		{"open_jobs", report.KindCapacity, func(e *report.Event) { e.OpenJobs = -1 }},
		{"a known kind", report.Kind("Nope"), func(*report.Event) {}},
	}
	for _, c := range cases {
		e := valid(c.kind)
		if c.kind == "Nope" {
			e = valid(report.KindContainerStored)
			e.Kind = c.kind
		}
		c.mut(&e)
		err := e.Validate()
		if !errors.Is(err, report.ErrInvalidEvent) {
			t.Errorf("%s/%s: err = %v, want ErrInvalidEvent", c.kind, c.name, err)
			continue
		}
		if want := c.name; !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q does not name %q", c.kind, err, want)
		}
	}
}

func TestACapacitySampleWithNoOpenJobsIsValid(t *testing.T) {
	e := valid(report.KindCapacity)
	e.OpenJobs = 0
	if err := e.Validate(); err != nil {
		t.Fatalf("an idle AS/RS publishes open_jobs 0: %v", err)
	}
}

func TestAnAvailableCountEqualToTheTotalIsConsistent(t *testing.T) {
	e := valid(report.KindCapacity)
	e.UnitsAvailable = e.UnitsTotal
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	e.UnitsTotal, e.UnitsAvailable = 0, 0
	if err := e.Validate(); err != nil {
		t.Fatalf("an AS/RS with no units yet is valid: %v", err)
	}
}

func TestNormalizersKeepABoundedCodeOnlyVocabulary(t *testing.T) {
	for _, r := range report.FailureReasons() {
		if report.NormalizeReason(r) != r {
			t.Errorf("reason %q must be kept", r)
		}
	}
	if len(report.FailureReasons()) != 9 {
		t.Errorf("the asyncapi lists 9 reasons, got %v", report.FailureReasons())
	}
	if got := report.NormalizeReason("free text"); got != report.UnrecognisedValue() {
		t.Errorf("an unknown reason = %q", got)
	}
	for _, s := range []string{"IDLE", "EXECUTE", "HELD"} {
		if report.NormalizeState(s) != s {
			t.Errorf("state %q must be kept", s)
		}
	}
	if report.NormalizeState("SUSPENDED") != report.UnrecognisedValue() {
		t.Error("an unknown state is UNRECOGNISED")
	}
	for _, s := range []string{"READ", "NO_READ", "MISMATCH"} {
		if report.NormalizeScan(s) != s {
			t.Errorf("scan %q must be kept", s)
		}
	}
	if report.NormalizeScan("?") != report.UnrecognisedValue() {
		t.Error("an unknown scan result is UNRECOGNISED")
	}
	for _, s := range []string{"STORE", "RETRIEVE"} {
		if report.NormalizeJobKind(s) != s {
			t.Errorf("job kind %q must be kept", s)
		}
	}
	if report.NormalizeJobKind("MOVE") != report.UnrecognisedValue() {
		t.Error("an unknown job kind is UNRECOGNISED")
	}
	if report.UnrecognisedValue() != "UNRECOGNISED" {
		t.Error("the sentinel is UNRECOGNISED")
	}
}

func TestHeldStateIsTheOnlyDowntimeState(t *testing.T) {
	if report.HeldState() != "HELD" || report.MaxFailureKinds() != 5 {
		t.Fatalf("held %q, max kinds %d", report.HeldState(), report.MaxFailureKinds())
	}
}

func TestNotYetNamesWhatEachNullKPINeeds(t *testing.T) {
	got := report.NotYet()
	if len(got) != 2 || got[0].KPI != "port_utilisation" || got[1].KPI != "downtime_sub_periods" {
		t.Fatalf("NotYet() = %+v", got)
	}
	if got[0].Needs == "" || got[1].Needs == "" {
		t.Fatal("each documented null must say what it needs")
	}
}

func TestAPositionBlockFactNeedsItsBlockID(t *testing.T) {
	for _, k := range []report.Kind{report.KindPositionBlocked, report.KindPositionUnblocked} {
		e := valid(k)
		e.BlockID = ""
		if err := e.Validate(); !errors.Is(err, report.ErrInvalidEvent) || !strings.Contains(err.Error(), "block_id") {
			t.Errorf("%s without block_id: %v", k, err)
		}
	}
	e := valid(report.KindPositionBlocked)
	e.JobID = ""
	if err := e.Validate(); err == nil || !strings.Contains(err.Error(), "storage_job_id") {
		t.Errorf("StoragePositionBlocked without storage_job_id: %v", err)
	}
}
