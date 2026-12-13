package analyticsstore_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// store is what both twins implement: the writer and the reader port.
type store interface {
	report.Projection
	report.Reader
	report.BlockHistory
}

// runContract is THE contract of the analytical store (ADR 0006). It runs
// against MemoryStore (memory_test.go) and against real Postgres
// (postgres_integration_test.go); newStore returns an EMPTY store.
func runContract(t *testing.T, newStore func(t *testing.T) store) {
	t.Run("an empty store answers empty, non-nil aggregates", func(t *testing.T) { contractEmpty(t, newStore(t)) })
	t.Run("a replayed id is a no-op", func(t *testing.T) { contractReplay(t, newStore(t)) })
	t.Run("throughput per day, asrs and port", func(t *testing.T) { contractThroughput(t, newStore(t)) })
	t.Run("failures per day and normalised reason", func(t *testing.T) { contractFailures(t, newStore(t)) })
	t.Run("unit states come with the carry-in", func(t *testing.T) { contractUnitStates(t, newStore(t)) })
	t.Run("capacity samples come with the carry-in", func(t *testing.T) { contractCapacity(t, newStore(t)) })
	t.Run("the freshness basis is the newest CloudEvents time", func(t *testing.T) { contractLastEvent(t, newStore(t)) })
	t.Run("an invalid fact is rejected and leaves nothing", func(t *testing.T) { contractRejected(t, newStore(t)) })
	t.Run("position blocks keep their history", func(t *testing.T) { contractPositionBlocks(t, newStore(t)) })
}

var (
	ctx       = context.Background()
	nov3      = time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	nov4      = nov3.Add(24 * time.Hour)
	fullRange = report.Range{From: nov3, To: nov3.Add(48 * time.Hour)}
	allAsrs   = report.Query{Range: fullRange}
)

// seeder applies facts; every event gets a fresh id and a CloudEvents time one
// minute after its business instant.
type seeder struct {
	t   *testing.T
	s   store
	seq int
}

func (d *seeder) apply(e report.Event) {
	d.t.Helper()
	d.seq++
	e.EventID = fmt.Sprintf("evt-%d", d.seq)
	e.At = e.OccurredAt.Add(time.Minute)
	if e.AsrsID == "" {
		e.AsrsID = "ASRS1"
	}
	if applied, err := d.s.Apply(ctx, e); err != nil || !applied {
		d.t.Fatalf("apply %s %s: applied=%v err=%v", e.Kind, e.EventID, applied, err)
	}
}

func (d *seeder) stored(asrs, job, port string, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindContainerStored, AsrsID: asrs, JobID: job, ContainerID: "C-" + job, PortID: port, OccurredAt: at})
}

func (d *seeder) presented(asrs, job, port, scan string, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindContainerPresented, AsrsID: asrs, JobID: job, ContainerID: "C-" + job, PortID: port, ScanResult: scan, OccurredAt: at})
}

func (d *seeder) failed(asrs, job, reason string, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindJobFailed, AsrsID: asrs, JobID: job, JobKind: "RETRIEVE", Reason: reason, PLCReason: "X", OccurredAt: at})
}

func (d *seeder) unit(asrs, unit, state string, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindUnitState, AsrsID: asrs, UnitID: unit, Aisle: 1, State: state, PreviousState: "IDLE", OccurredAt: at})
}

func (d *seeder) capacity(asrs string, total, open int, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindCapacity, AsrsID: asrs, UnitsTotal: total, UnitsAvailable: total, OpenJobs: open, OccurredAt: at})
}

func contractEmpty(t *testing.T, s store) {
	tp, err := s.Throughput(ctx, allAsrs)
	if err != nil || tp == nil || len(tp) != 0 {
		t.Fatalf("throughput = %#v, %v; want empty non-nil", tp, err)
	}
	f, err := s.Failures(ctx, allAsrs)
	if err != nil || f == nil || len(f) != 0 {
		t.Fatalf("failures = %#v, %v; want empty non-nil", f, err)
	}
	u, err := s.UnitStates(ctx, allAsrs)
	if err != nil || u == nil || len(u) != 0 {
		t.Fatalf("unit states = %#v, %v; want empty non-nil", u, err)
	}
	c, err := s.Capacity(ctx, allAsrs)
	if err != nil || c == nil || len(c) != 0 {
		t.Fatalf("capacity = %#v, %v; want empty non-nil", c, err)
	}
	if last, err := s.LastEventAt(ctx); err != nil || last != nil {
		t.Fatalf("last = %v, %v; want nil", last, err)
	}
}

func contractReplay(t *testing.T, s store) {
	e := report.Event{Kind: report.KindContainerStored, EventID: "evt-1", AsrsID: "ASRS1", JobID: "sj1", ContainerID: "C1", PortID: "IN1", At: nov3.Add(time.Hour), OccurredAt: nov3}
	if applied, err := s.Apply(ctx, e); err != nil || !applied {
		t.Fatalf("first apply: %v %v", applied, err)
	}
	if applied, err := s.Apply(ctx, e); err != nil || applied {
		t.Fatalf("replay: applied=%v err=%v; want a no-op", applied, err)
	}
	tp, err := s.Throughput(ctx, allAsrs)
	if err != nil || len(tp) != 1 || tp[0].Stored != 1 {
		t.Fatalf("throughput after a replay = %+v, %v; want one container", tp, err)
	}
}

func contractThroughput(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.stored("ASRS1", "s1", "IN1", nov3.Add(10*time.Hour))
	d.stored("ASRS1", "s2", "IN1", nov3.Add(11*time.Hour))
	d.stored("ASRS1", "s3", "IN2", nov4.Add(-time.Second)) // the last second of nov3
	d.stored("ASRS1", "s4", "IN1", nov4)                   // the first instant of nov4
	d.stored("ASRS1", "s5", "IN1", fullRange.To)           // exactly at To (exclusive): outside
	d.stored("ASRS1", "s6", "IN1", nov3.Add(-time.Second)) // one second before From: outside
	d.stored("ASRS1", "s1", "IN1", nov3.Add(12*time.Hour)) // the same job again (another event id): counts once
	d.presented("ASRS1", "r1", "OUT1", "READ", nov3.Add(13*time.Hour))
	d.presented("ASRS1", "r2", "OUT1", "NO_READ", nov3.Add(14*time.Hour))
	d.presented("ASRS1", "r3", "OUT2", "MISMATCH", nov4.Add(time.Hour))
	d.stored("ASRS2", "x1", "IN1", nov3.Add(time.Hour))
	got, err := s.Throughput(ctx, allAsrs)
	if err != nil {
		t.Fatal(err)
	}
	want := []report.PortDay{
		{AsrsID: "ASRS1", Day: nov3, PortID: "IN1", Stored: 2},
		{AsrsID: "ASRS1", Day: nov3, PortID: "IN2", Stored: 1},
		{AsrsID: "ASRS1", Day: nov3, PortID: "OUT1", Presented: 2},
		{AsrsID: "ASRS1", Day: nov4, PortID: "IN1", Stored: 1},
		{AsrsID: "ASRS1", Day: nov4, PortID: "OUT2", Presented: 1},
		{AsrsID: "ASRS2", Day: nov3, PortID: "IN1", Stored: 1},
	}
	assertEqual(t, "throughput", got, want, func(g, w report.PortDay) bool {
		return sameDay(g.Day, w.Day) && g.AsrsID == w.AsrsID && g.PortID == w.PortID && g.Stored == w.Stored && g.Presented == w.Presented
	})

	one, err := s.Throughput(ctx, report.Query{Range: fullRange, AsrsID: "ASRS2"})
	if err != nil || len(one) != 1 || one[0].AsrsID != "ASRS2" {
		t.Fatalf("an asrs_id filter = %+v, %v", one, err)
	}
	day, err := s.Throughput(ctx, report.Query{Range: report.Range{From: nov4, To: fullRange.To}})
	if err != nil || len(day) != 2 {
		t.Fatalf("a one-day range = %+v, %v", day, err)
	}
}

func contractFailures(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.failed("ASRS1", "f1", "EQUIPMENT_FAULT", nov3.Add(time.Hour))
	d.failed("ASRS1", "f2", "EQUIPMENT_FAULT", nov3.Add(2*time.Hour))
	d.failed("ASRS1", "f3", "CANCELLED", nov3.Add(3*time.Hour))
	d.failed("ASRS1", "f4", "A NAME THAT IS NOT A CODE", nov3.Add(4*time.Hour))
	d.failed("ASRS1", "f5", "PORT_OCCUPIED", nov4.Add(time.Hour))
	d.failed("ASRS1", "f6", "PORT_OCCUPIED", fullRange.To) // outside
	d.failed("ASRS2", "f7", "CANCELLED", nov3.Add(time.Hour))
	got, err := s.Failures(ctx, report.Query{Range: fullRange, AsrsID: "ASRS1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []report.FailureDay{
		{AsrsID: "ASRS1", Day: nov3, Reason: "CANCELLED", Count: 1},
		{AsrsID: "ASRS1", Day: nov3, Reason: "EQUIPMENT_FAULT", Count: 2},
		{AsrsID: "ASRS1", Day: nov3, Reason: "UNRECOGNISED", Count: 1},
		{AsrsID: "ASRS1", Day: nov4, Reason: "PORT_OCCUPIED", Count: 1},
	}
	assertEqual(t, "failures", got, want, func(g, w report.FailureDay) bool {
		return sameDay(g.Day, w.Day) && g.AsrsID == w.AsrsID && g.Reason == w.Reason && g.Count == w.Count
	})
}

func contractUnitStates(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.unit("ASRS1", "U1", "HELD", nov3.Add(-5*time.Hour))    // older than the carry-in: not returned
	d.unit("ASRS1", "U1", "IDLE", nov3.Add(-2*time.Hour))    // the carry-in of U1
	d.unit("ASRS1", "U1", "HELD", nov3.Add(3*time.Hour))     // in range
	d.unit("ASRS1", "U2", "HELD", nov3.Add(-30*time.Hour))   // the carry-in of U2 (a long fault)
	d.unit("ASRS1", "U2", "SUSPENDED", fullRange.To)         // outside (To is exclusive)
	d.unit("ASRS2", "U1", "HELD", nov3.Add(-time.Hour))      // another asrs' carry-in
	d.unit("ASRS1", "U3", "EXECUTE", nov3.Add(4*time.Hour))  // in range, no carry-in
	d.unit("ASRS1", "U3", "WHATEVER", nov3.Add(5*time.Hour)) // normalised
	got, err := s.UnitStates(ctx, report.Query{Range: fullRange, AsrsID: "ASRS1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []report.UnitChange{
		{AsrsID: "ASRS1", UnitID: "U1", State: "IDLE", At: nov3.Add(-2 * time.Hour)},
		{AsrsID: "ASRS1", UnitID: "U1", State: "HELD", At: nov3.Add(3 * time.Hour)},
		{AsrsID: "ASRS1", UnitID: "U2", State: "HELD", At: nov3.Add(-30 * time.Hour)},
		{AsrsID: "ASRS1", UnitID: "U3", State: "EXECUTE", At: nov3.Add(4 * time.Hour)},
		{AsrsID: "ASRS1", UnitID: "U3", State: "UNRECOGNISED", At: nov3.Add(5 * time.Hour)},
	}
	assertEqual(t, "unit states", got, want, func(g, w report.UnitChange) bool {
		return g.At.Equal(w.At) && g.At.Location() == time.UTC && g.AsrsID == w.AsrsID && g.UnitID == w.UnitID && g.State == w.State
	})
	all, err := s.UnitStates(ctx, allAsrs)
	if err != nil || len(all) != 6 {
		t.Fatalf("every asrs: %d rows, %v; want 6 (ASRS2's carry-in too)", len(all), err)
	}
}

func contractCapacity(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.capacity("ASRS1", 4, 5, nov3.Add(-10*time.Hour)) // older: not returned
	d.capacity("ASRS1", 4, 0, nov3.Add(-time.Hour))    // the carry-in
	d.capacity("ASRS1", 3, 2, nov3.Add(time.Hour))
	d.capacity("ASRS1", 3, 1, fullRange.To) // outside
	d.capacity("ASRS2", 2, 1, nov3.Add(2*time.Hour))
	got, err := s.Capacity(ctx, report.Query{Range: fullRange, AsrsID: "ASRS1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []report.CapacitySample{
		{AsrsID: "ASRS1", At: nov3.Add(-time.Hour), UnitsTotal: 4, OpenJobs: 0},
		{AsrsID: "ASRS1", At: nov3.Add(time.Hour), UnitsTotal: 3, OpenJobs: 2},
	}
	assertEqual(t, "capacity", got, want, func(g, w report.CapacitySample) bool {
		return g.At.Equal(w.At) && g.At.Location() == time.UTC && g.AsrsID == w.AsrsID && g.UnitsTotal == w.UnitsTotal && g.OpenJobs == w.OpenJobs
	})
}

func contractLastEvent(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.stored("ASRS1", "s1", "IN1", nov3.Add(5*time.Hour))
	d.failed("ASRS1", "f1", "CANCELLED", nov3.Add(2*time.Hour))
	last, err := s.LastEventAt(ctx)
	newest := nov3.Add(5*time.Hour + time.Minute)
	if err != nil || last == nil || !last.Equal(newest) || last.Location() != time.UTC {
		t.Fatalf("last = %v, %v; want %v UTC (the newest, not the last applied)", last, err, newest)
	}
}

func contractRejected(t *testing.T, s store) {
	base := report.Event{EventID: "evt-bad", AsrsID: "ASRS1", At: nov3, OccurredAt: nov3}
	mk := func(id string, mut func(*report.Event)) report.Event {
		e := base
		e.EventID = id
		mut(&e)
		return e
	}
	bad := []report.Event{
		mk("evt-bad-1", func(e *report.Event) { e.Kind = report.KindContainerStored }),                                   // no job id
		mk("evt-bad-2", func(e *report.Event) { e.Kind, e.JobID, e.ContainerID = report.KindContainerStored, "j", "c" }), // no port
		mk("evt-bad-3", func(e *report.Event) { e.Kind, e.UnitID = report.KindUnitState, "U1" }),                         // no state
		mk("evt-bad-4", func(e *report.Event) { e.Kind, e.UnitsTotal, e.UnitsAvailable = report.KindCapacity, 1, 2 }),    // more available than total
		mk("evt-bad-5", func(e *report.Event) { e.Kind = "Unknown" }),                                                    // unknown kind
		mk("evt-bad-6", func(e *report.Event) { e.Kind, e.JobID, e.JobKind = report.KindJobFailed, "j", "STORE" }),       // no reason
	}
	for _, e := range bad {
		if applied, err := s.Apply(ctx, e); applied || !errors.Is(err, report.ErrRejected) {
			t.Errorf("%s: applied=%v err=%v; want ErrRejected", e.EventID, applied, err)
		}
	}
	if last, err := s.LastEventAt(ctx); err != nil || last != nil {
		t.Fatalf("a rejected fact must leave no mark, last = %v, %v", last, err)
	}
}

func sameDay(a, b time.Time) bool { return a.Equal(b) && a.Location() == time.UTC }

func assertEqual[T any](t *testing.T, what string, got, want []T, eq func(g, w T) bool) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %+v\nwant %+v", what, got, want)
	}
	for i := range want {
		if !eq(got[i], want[i]) {
			t.Errorf("%s row %d = %+v, want %+v", what, i, got[i], want[i])
		}
	}
}

func contractPositionBlocks(t *testing.T, s store) {
	blocked := report.Event{Kind: report.KindPositionBlocked, EventID: "evt-b1", AsrsID: "ASRS1", BlockID: "blk-1", JobID: "sj-1",
		Reason: "POSITION_OCCUPIED", At: nov3.Add(time.Hour), OccurredAt: nov3}
	released := report.Event{Kind: report.KindPositionUnblocked, EventID: "evt-u1", AsrsID: "ASRS1", BlockID: "blk-1",
		At: nov4.Add(time.Hour), OccurredAt: nov4}
	other := report.Event{Kind: report.KindPositionBlocked, EventID: "evt-b2", AsrsID: "ASRS2", BlockID: "blk-2", JobID: "sj-2",
		Reason: "POSITION_BLOCKED", At: nov3.Add(time.Hour), OccurredAt: nov3}
	for _, e := range []report.Event{blocked, released, other} {
		if applied, err := s.Apply(ctx, e); err != nil || !applied {
			t.Fatalf("apply %s: %v %v", e.EventID, applied, err)
		}
	}
	if applied, err := s.Apply(ctx, released); err != nil || applied {
		t.Fatalf("replay: applied=%v err=%v; want a no-op", applied, err)
	}
	assertReleasedBlock(t, s)
	open, err := s.PositionBlocks(ctx, "ASRS2")
	if err != nil || len(open) != 1 || open[0].UnblockedAt != nil {
		t.Fatalf("an open block = %+v, %v", open, err)
	}
}

func assertReleasedBlock(t *testing.T, s store) {
	t.Helper()
	got, err := s.PositionBlocks(ctx, "ASRS1")
	if err != nil || len(got) != 1 {
		t.Fatalf("history = %+v, %v", got, err)
	}
	b := got[0]
	if b.BlockID != "blk-1" || b.StorageJobID != "sj-1" || b.Reason != "POSITION_OCCUPIED" || !b.BlockedAt.Equal(nov3) {
		t.Fatalf("block = %+v", b)
	}
	if b.UnblockedAt == nil || !b.UnblockedAt.Equal(nov4) {
		t.Fatalf("release instant = %v, want %s", b.UnblockedAt, nov4)
	}
}
