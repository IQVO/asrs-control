package report_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

func TestBuildThroughputPerHourAndPortsOnAFullDay(t *testing.T) {
	in := report.Inputs{Throughput: []report.PortDay{
		{AsrsID: "A", Day: d3, PortID: "OUT2", Presented: 6},
		{AsrsID: "A", Day: d3, PortID: "IN1", Stored: 12},
		{AsrsID: "A", Day: d3, PortID: "OUT1", Presented: 6, Stored: 0},
	}}
	r := one(t, report.Build(in, rng3(), long))
	if r.ContainersStored != 12 || r.ContainersPresented != 12 {
		t.Fatalf("row = %+v", r)
	}
	near(t, "throughput_per_hour", r.ThroughputPerHour, 1) // 24 containers / 24 h
	want := []report.PortCount{{PortID: "IN1", Stored: 12}, {PortID: "OUT1", Presented: 6}, {PortID: "OUT2", Presented: 6}}
	if !reflect.DeepEqual(r.Ports, want) {
		t.Fatalf("ports = %+v, want %+v", r.Ports, want)
	}
}

func TestBuildThroughputPerHourDividesByTheObservedPartOfTheDay(t *testing.T) {
	in := report.Inputs{Throughput: []report.PortDay{{AsrsID: "A", Day: d3, PortID: "IN1", Stored: 10}}}
	r := one(t, report.Build(in, rng3(), at(10, 0)))
	near(t, "throughput_per_hour", r.ThroughputPerHour, 1)
}

func TestBuildBoundsTheFailureReasonsAndKeepsTheTotalExact(t *testing.T) {
	var fs []report.FailureDay
	for i, reason := range []string{"CANCELLED", "EQUIPMENT_FAULT", "EQUIPMENT_UNREACHABLE", "COMMAND_REFUSED", "CONTAINER_NOT_AT_PORT", "PORT_OCCUPIED", "UNRECOGNISED"} {
		fs = append(fs, report.FailureDay{AsrsID: "A", Day: d3, Reason: reason, Count: 10 - i}) // 10 9 8 7 6 5 4
	}
	r := one(t, report.Build(report.Inputs{Failures: fs}, rng3(), long))
	if len(r.FailuresByReason) != 5 || r.FailuresByReason[4].Kind != "CONTAINER_NOT_AT_PORT" || r.FailuresOther != 9 || r.JobsFailed != 49 {
		t.Fatalf("row = %+v", r)
	}
	if r.ContainersStored != 0 || r.ContainersPresented != 0 || r.ThroughputPerHour == nil || *r.ThroughputPerHour != 0 {
		t.Fatalf("a day with failures only has zero throughput, not nil: %+v", r)
	}
	if r.Ports == nil || len(r.Ports) != 0 {
		t.Fatalf("ports must be a non-nil empty slice, got %#v", r.Ports)
	}
}

func TestBuildMergesTheSameReasonOfTheSameDayAcrossUnitsOfInput(t *testing.T) {
	fs := []report.FailureDay{{AsrsID: "A", Day: d3, Reason: "X", Count: 1}, {AsrsID: "A", Day: d3, Reason: "X", Count: 2}}
	r := one(t, report.Build(report.Inputs{Failures: fs}, rng3(), long))
	if r.JobsFailed != 3 || len(r.FailuresByReason) != 1 || r.FailuresByReason[0].Count != 3 {
		t.Fatalf("row = %+v", r)
	}
}

func TestBuildDropsInputsOutsideTheRange(t *testing.T) {
	in := report.Inputs{Throughput: []report.PortDay{{AsrsID: "A", Day: d3.Add(-24 * time.Hour), PortID: "IN1", Stored: 1}}}
	if rows := report.Build(in, rng3(), long); len(rows) != 0 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestPortUtilisationIsNeverAGuess(t *testing.T) {
	r := one(t, report.Build(report.Inputs{Throughput: []report.PortDay{{AsrsID: "A", Day: d3, PortID: "IN1", Stored: 1}}}, rng3(), long))
	if r.PortUtilisation != nil {
		t.Fatalf("port utilisation = %v: it needs PortReleased, which is not published", *r.PortUtilisation)
	}
}
