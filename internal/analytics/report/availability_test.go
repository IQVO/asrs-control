package report_test

import (
	"math"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

const hour = 3600.0

func near(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", name, want)
	}
	if math.Abs(*got-want) > 1e-9 {
		t.Fatalf("%s = %v, want %v", name, *got, want)
	}
}

// FEM 9.222 section 7.3: 3, 5, 10 and 5 hours of downtime in 100 hours of
// service, elements in series (k = 1), give 77 percent.
func TestEtaEReproducesTheFEM73Example(t *testing.T) {
	got := report.EtaE(100*hour, []report.Term{{K: 1, Downtime: 3 * hour}, {K: 1, Downtime: 5 * hour}, {K: 1, Downtime: 10 * hour}, {K: 1, Downtime: 5 * hour}})
	near(t, "eta_E", got, 0.77)
}

func TestEtaEWeightsIdenticalParallelElementsByOneOverN(t *testing.T) {
	// two identical aisles, one down for 10 of 100 hours: (100 - 10/2)/100
	got := report.EtaE(100*hour, []report.Term{{K: 0.5, Downtime: 10 * hour}, {K: 0.5, Downtime: 0}})
	near(t, "eta_E", got, 0.95)
}

func TestEtaEWithNothingObservedIsNil(t *testing.T) {
	for _, tE := range []float64{0, -1} {
		if got := report.EtaE(tE, nil); got != nil {
			t.Errorf("EtaE(%v) = %v, want nil", tE, *got)
		}
	}
	got := report.EtaE(hour, nil)
	near(t, "no downtime", got, 1)
}

var (
	d3   = time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	long = time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC) // "now" well after day 3
)

func at(h, m int) time.Time { return d3.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }

func rng3() report.Range { return report.Range{From: d3, To: d3.Add(24 * time.Hour)} }

func one(t *testing.T, rows []report.AsrsRow) report.AsrsRow {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("rows = %d: %+v", len(rows), rows)
	}
	return rows[0]
}

func TestBuildOfNothingIsAnEmptyNonNilSlice(t *testing.T) {
	for _, rows := range [][]report.AsrsRow{report.Build(report.Inputs{}, rng3(), long)} {
		if rows == nil || len(rows) != 0 {
			t.Fatalf("rows = %#v, want empty non-nil", rows)
		}
	}
}

// One held interval of two hours on one of two identical aisles, with work
// open from 08:00 to 20:00.
func TestBuildComputesFEMAvailabilityOverTheDay(t *testing.T) {
	in := report.Inputs{
		Units: []report.UnitChange{
			{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(10, 0)},
			{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(12, 0)},
		},
		Capacity: []report.CapacitySample{
			{AsrsID: "A", At: at(8, 0), UnitsTotal: 2, OpenJobs: 1},
			{AsrsID: "A", At: at(20, 0), UnitsTotal: 2, OpenJobs: 0},
		},
	}
	r := one(t, report.Build(in, rng3(), long))
	a := r.Availability
	if a.Units != 2 || a.Faults != 1 || a.ObservedSeconds != 24*hour || a.OperatingSeconds != 12*hour || a.DowntimeSeconds != 2*hour {
		t.Fatalf("availability = %+v", a)
	}
	near(t, "eta_E", a.EtaE, (24*hour-1*hour)/(24*hour))
	near(t, "eta_Btr", a.EtaBtr, (12*hour-1*hour)/(12*hour))
	near(t, "MTTR", a.MTTRSeconds, 2*hour)
	near(t, "MTBF", a.MTBFSeconds, 2*24*hour-2*hour)
	near(t, "A", a.Availability, (2*24*hour-2*hour)/(2*24*hour-2*hour+2*hour))
}

func TestBuildCarriesAHeldStateInFromBeforeTheDay(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: d3.Add(-time.Hour)}, // carry-in: 23:00 the day before
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(1, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.DowntimeSeconds != hour || a.Faults != 1 || a.Units != 1 {
		t.Fatalf("availability = %+v", a)
	}
	near(t, "eta_E", a.EtaE, 1-1.0/24)
	near(t, "MTTR is the whole fault, not the clipped part", a.MTTRSeconds, 2*hour)
	if a.EtaBtr != nil {
		t.Fatalf("no operating time, eta_Btr = %v", *a.EtaBtr)
	}
}

func TestBuildClipsAnOpenFaultAtNowAndDoesNotCountItClosed(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(22, 0)}}}
	now := at(23, 0)
	a := one(t, report.Build(in, rng3(), now)).Availability
	if a.ObservedSeconds != 23*hour || a.DowntimeSeconds != hour || a.Faults != 0 {
		t.Fatalf("availability = %+v", a)
	}
	if a.MTTRSeconds != nil || a.MTBFSeconds != nil || a.Availability != nil {
		t.Fatalf("no closed fault: MTTR/MTBF/A must be nil, got %+v", a)
	}
	near(t, "eta_E", a.EtaE, 22.0/23)
}

func TestBuildSkipsADayThatHasNotStarted(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(0, 0)}}}
	if rows := report.Build(in, rng3(), d3); len(rows) != 0 {
		t.Fatalf("rows = %+v, want none: the window is empty", rows)
	}
}

func TestBuildCountsTheUnitsSeenWhenNoCapacitySampleSaysHowMany(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(0, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(6, 0)},
		{AsrsID: "A", UnitID: "U2", State: "EXECUTE", At: at(1, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.Units != 2 {
		t.Fatalf("units = %d, want the 2 seen", a.Units)
	}
	near(t, "eta_E", a.EtaE, 1-6.0/2/24)
}

func TestBuildUsesTheLargerOfTheSampledAndSeenUnitCount(t *testing.T) {
	in := report.Inputs{
		Units: []report.UnitChange{
			{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(1, 0)},
			{AsrsID: "A", UnitID: "U2", State: "IDLE", At: at(1, 0)},
			{AsrsID: "A", UnitID: "U3", State: "IDLE", At: at(1, 0)},
		},
		Capacity: []report.CapacitySample{{AsrsID: "A", At: at(2, 0), UnitsTotal: 1}},
	}
	if a := one(t, report.Build(in, rng3(), long)).Availability; a.Units != 3 {
		t.Fatalf("units = %d, want 3", a.Units)
	}
	in.Capacity = []report.CapacitySample{{AsrsID: "A", At: at(2, 0), UnitsTotal: 5}}
	if a := one(t, report.Build(in, rng3(), long)).Availability; a.Units != 5 {
		t.Fatalf("units = %d, want 5", a.Units)
	}
}

func TestBuildIgnoresACapacitySampleAfterTheWindowForTheUnitCount(t *testing.T) {
	in := report.Inputs{
		Units: []report.UnitChange{{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(1, 0)}},
		Capacity: []report.CapacitySample{
			{AsrsID: "A", At: at(2, 0), UnitsTotal: 2},
			{AsrsID: "A", At: d3.Add(30 * time.Hour), UnitsTotal: 9},
		},
	}
	if a := one(t, report.Build(in, rng3(), long)).Availability; a.Units != 2 {
		t.Fatalf("units = %d, want 2 (the day-after sample is not known yet)", a.Units)
	}
}

func TestBuildWithNoUnitKnowledgeHasNoAvailability(t *testing.T) {
	in := report.Inputs{Throughput: []report.PortDay{{AsrsID: "A", Day: d3, PortID: "IN1", Stored: 2}}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.Units != 0 || a.EtaE != nil || a.EtaBtr != nil || a.DowntimeSeconds != 0 {
		t.Fatalf("availability = %+v", a)
	}
}

func TestBuildTreatsAnUnrecognisedStateAsNoDowntime(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "UNRECOGNISED", At: at(1, 0)},
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(2, 0)},
		{AsrsID: "A", UnitID: "U1", State: "UNRECOGNISED", At: at(3, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.DowntimeSeconds != hour || a.Faults != 1 {
		t.Fatalf("availability = %+v", a)
	}
}

func TestBuildOrdersChangesByInstantWhateverTheInputOrder(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(5, 0)},
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(3, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.DowntimeSeconds != 2*hour {
		t.Fatalf("downtime = %v, want 2h", a.DowntimeSeconds)
	}
}

func TestBuildHoldsAnOperatingSampleUntilTheNextOne(t *testing.T) {
	in := report.Inputs{Capacity: []report.CapacitySample{
		{AsrsID: "A", At: at(22, 0), UnitsTotal: 1, OpenJobs: 3},          // open to the end of the day
		{AsrsID: "A", At: d3.Add(-time.Hour), UnitsTotal: 1, OpenJobs: 1}, // carry-in, replaced at 01:00
		{AsrsID: "A", At: at(1, 0), UnitsTotal: 1, OpenJobs: 0},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.OperatingSeconds != 2*hour+1*hour {
		t.Fatalf("operating = %v, want 3h (23:00-01:00 clipped to 00:00-01:00, 22:00-24:00)", a.OperatingSeconds)
	}
}

func TestBuildSplitsTheDaysAndTheAsrsAndOrdersThem(t *testing.T) {
	d4 := d3.Add(24 * time.Hour)
	in := report.Inputs{
		Throughput: []report.PortDay{
			{AsrsID: "B", Day: d3, PortID: "IN1", Stored: 1},
			{AsrsID: "A", Day: d4, PortID: "IN1", Stored: 1},
			{AsrsID: "A", Day: d3, PortID: "OUT1", Presented: 1},
		},
		Units: []report.UnitChange{
			{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(23, 0)},
			{AsrsID: "A", UnitID: "U1", State: "IDLE", At: d4.Add(time.Hour)},
		},
	}
	rows := report.Build(in, report.Range{From: d3, To: d4.Add(24 * time.Hour)}, long)
	var got []string
	for _, r := range rows {
		got = append(got, r.AsrsID+"/"+report.FormatDay(r.Day))
	}
	want := []string{"A/2026-11-03", "A/2026-11-04", "B/2026-11-03"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	if rows[0].Availability.Faults != 0 || rows[1].Availability.Faults != 1 {
		t.Fatalf("the fault closes on day 4: %+v / %+v", rows[0].Availability, rows[1].Availability)
	}
}

func TestBuildMakesARowForADayWithOnlyAHeldIntervalOverlapping(t *testing.T) {
	d5 := d3.Add(48 * time.Hour)
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(23, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: d5.Add(time.Hour)},
	}}
	rows := report.Build(in, report.Range{From: d3, To: d5.Add(24 * time.Hour)}, long)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want the fault's three days: %+v", len(rows), rows)
	}
	if mid := rows[1]; mid.Availability.DowntimeSeconds != 24*hour || mid.Availability.Faults != 0 {
		t.Fatalf("day 4 is down all day: %+v", mid.Availability)
	}
}

// Two faults of different lengths on two identical aisles: every divisor and
// factor of MTTR, MTBF and A is exercised (one fault of one aisle would hide a
// mutated operator).
func TestBuildAveragesSeveralFaultsAcrossSeveralUnits(t *testing.T) {
	in := report.Inputs{
		Units: []report.UnitChange{
			{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(1, 0)},
			{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(2, 0)}, // 1 h
			{AsrsID: "A", UnitID: "U2", State: "HELD", At: at(5, 0)},
			{AsrsID: "A", UnitID: "U2", State: "IDLE", At: at(8, 0)}, // 3 h
		},
		Capacity: []report.CapacitySample{{AsrsID: "A", At: at(0, 0), UnitsTotal: 2}},
	}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.Faults != 2 || a.Units != 2 || a.DowntimeSeconds != 4*hour {
		t.Fatalf("availability = %+v", a)
	}
	near(t, "MTTR", a.MTTRSeconds, 2*hour)                       // (1 h + 3 h) / 2
	near(t, "MTBF", a.MTBFSeconds, (2*24*hour-4*hour)/2)         // (n*tE - sum tA) / faults
	near(t, "A", a.Availability, (22.0*hour)/(22.0*hour+2*hour)) // MTBF / (MTBF + MTTR)
	near(t, "eta_E", a.EtaE, 1-4.0/2/24)
}

// A fault that opens and closes at one instant followed by a hold to the end of
// the day: no uptime and no repair time, so MTBF + MTTR is zero and the ratio
// has no value (null), not a NaN the JSON encoder would refuse.
func TestBuildGivesNoAvailabilityWhenMTBFAndMTTRAreBothZero(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(0, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(0, 0)},
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(0, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.Faults != 1 || a.MTTRSeconds == nil || *a.MTTRSeconds != 0 || a.MTBFSeconds == nil || *a.MTBFSeconds != 0 {
		t.Fatalf("availability = %+v", a)
	}
	if a.Availability != nil {
		t.Fatalf("availability = %v, want nil: 0/0 has no value", *a.Availability)
	}
}

func TestBuildDoesNotRestartAFaultOnARepeatedHeld(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(1, 0)},
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(2, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(4, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(5, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	if a.Faults != 1 || a.DowntimeSeconds != 3*hour {
		t.Fatalf("availability = %+v, want one fault of 3 h from the first HELD", a)
	}
}

// After a fault ended, a later day without any fact has no row: a day is not
// reported only because its AS/RS had faults on other days.
func TestBuildHasNoRowForADayAfterTheFaultEnded(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(10, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(12, 0)},
	}}
	rows := report.Build(in, report.Range{From: d3, To: d3.Add(72 * time.Hour)}, long)
	if len(rows) != 1 || !rows[0].Day.Equal(d3) {
		t.Fatalf("rows = %+v, want only the day of the fault", rows)
	}
}

// A machine down most of the day has a repair time above its time between
// failures: A is below one half, and still a value.
func TestBuildReportsAnAvailabilityBelowOneHalf(t *testing.T) {
	in := report.Inputs{Units: []report.UnitChange{
		{AsrsID: "A", UnitID: "U1", State: "HELD", At: at(1, 0)},
		{AsrsID: "A", UnitID: "U1", State: "IDLE", At: at(21, 0)},
	}}
	a := one(t, report.Build(in, rng3(), long)).Availability
	near(t, "MTTR", a.MTTRSeconds, 20*hour)
	near(t, "MTBF", a.MTBFSeconds, 4*hour)
	near(t, "A", a.Availability, 4.0/24)
}
