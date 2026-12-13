package scheduling_test

import (
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/domain/equipment"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/scheduling"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

var t0 = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func tiny() layout.Layout {
	return layout.Layout{ID: "ASRS1", Aisles: 1, Levels: 1, Slots: 2, DoubleDeep: true, Cost: layout.Cost{PerLevel: 1, PerSlot: 1},
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput}, {ID: "OUT9", Aisle: 1, Kind: layout.PortOutput}}}
}

func at(level, slot, depth int) layout.Position {
	return layout.Position{Aisle: 1, Level: level, Slot: slot, Depth: depth}
}

func job(id string, k storagejob.Kind, st storagejob.Status, container, port string, seq int64) *storagejob.Job {
	s := storagejob.State{ID: id, AsrsID: "ASRS1", Aisle: 1, Kind: k, ContainerID: container, PortID: port, Status: st, Seq: seq, AcceptedAt: t0}
	if k == storagejob.Store {
		s.To = at(1, 1, 1)
	}
	if k == storagejob.Reshuffle {
		s.ParentID, s.From, s.To, s.PortID = "p", at(1, 2, 1), at(1, 1, 1), ""
	}
	return storagejob.Rehydrate(s)
}

func put(t *testing.T, m *storagemap.Map, c string) layout.Position {
	t.Helper()
	p, err := m.ReserveStore("s-"+c, c, storagemap.Slow)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CompleteStore("s-"+c, c, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func idle() *equipment.Unit { return equipment.New("ASRS1", "A1", 1, t0) }

func expect(t *testing.T, d scheduling.Decision, a scheduling.Action, jobID string) {
	t.Helper()
	got := ""
	if d.Job != nil {
		got = d.Job.ID()
	}
	if d.Action != a || got != jobID {
		t.Fatalf("Next = %s %q, want %s %q", d.Action, got, a, jobID)
	}
}

func TestNothingRunsOnABusyOrHeldUnit(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	open := []*storagejob.Job{job("j1", storagejob.Store, storagejob.Queued, "C1", "IN1", 1)}
	busy := idle()
	_ = busy.Assign("j0")
	expect(t, scheduling.Next(m, busy, open), scheduling.None, "")
	held := idle()
	held.Report(equipment.Held, t0, t0)
	expect(t, scheduling.Next(m, held, open), scheduling.None, "")
	expect(t, scheduling.Next(m, idle(), nil), scheduling.None, "")
}

func TestTheOldestQueuedStoreDispatches(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	open := []*storagejob.Job{
		job("j0", storagejob.Store, storagejob.Done, "C0", "IN1", 1),
		job("j1", storagejob.Store, storagejob.Queued, "C1", "IN1", 2),
		job("j2", storagejob.Store, storagejob.Queued, "C2", "IN1", 3),
	}
	expect(t, scheduling.Next(m, idle(), open), scheduling.Dispatch, "j1")
}

func TestAQueuedReshuffleGoesFirst(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	open := []*storagejob.Job{
		job("j1", storagejob.Store, storagejob.Queued, "C1", "IN1", 1),
		job("r1", storagejob.Reshuffle, storagejob.Queued, "C9", "", 5),
	}
	expect(t, scheduling.Next(m, idle(), open), scheduling.Dispatch, "r1")
}

func TestAnUnblockedRetrieveToAFreePortDispatches(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	put(t, m, "A")
	open := []*storagejob.Job{job("r", storagejob.Retrieve, storagejob.Queued, "A", "OUT1", 1)}
	expect(t, scheduling.Next(m, idle(), open), scheduling.Dispatch, "r")
}

func TestABlockedRetrieveAsksForAReshuffleOfItsPosition(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	pa := put(t, m, "A") // S2-D2
	put(t, m, "B")       // S1-D2
	put(t, m, "C")       // S2-D1 blocks A
	d := scheduling.Next(m, idle(), []*storagejob.Job{job("r", storagejob.Retrieve, storagejob.Queued, "A", "OUT1", 1)})
	expect(t, d, scheduling.Reshuffle, "r")
	if d.Blocked != pa {
		t.Fatalf("Blocked = %s, want %s", d.Blocked, pa)
	}
}

func TestARetrieveOfAnUnknownContainerFails(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	d := scheduling.Next(m, idle(), []*storagejob.Job{job("r", storagejob.Retrieve, storagejob.Queued, "GHOST", "OUT1", 1)})
	expect(t, d, scheduling.Fail, "r")
	if d.Reason != storagejob.ReasonStorageMapMismatch {
		t.Fatalf("Reason = %s", d.Reason)
	}
}

func TestRetrievesToOnePortKeepTheirOrderAndAStoreMayOvertake(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	pa := put(t, m, "A")
	put(t, m, "B")
	_, _ = m.CompleteRetrieve("A", pa, "OUT1") // A waits on OUT1, pickup not confirmed
	open := []*storagejob.Job{
		job("r2", storagejob.Retrieve, storagejob.Queued, "B", "OUT1", 2),
		job("s3", storagejob.Store, storagejob.Queued, "C", "IN1", 3),
	}
	expect(t, scheduling.Next(m, idle(), open), scheduling.Dispatch, "s3")
	expect(t, scheduling.Next(m, idle(), open[:1]), scheduling.None, "")
}

func TestARetrieveWaitsBehindAnEarlierOneAwaitingArrival(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	put(t, m, "B")
	open := []*storagejob.Job{
		job("r1", storagejob.Retrieve, storagejob.AwaitingArrival, "A", "OUT1", 1),
		job("r2", storagejob.Retrieve, storagejob.Queued, "B", "OUT1", 2),
	}
	expect(t, scheduling.Next(m, idle(), open), scheduling.None, "")
}

func TestALaterRetrieveToTheSamePortNeverOvertakesAWaitingOne(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	pa := put(t, m, "A")
	put(t, m, "B")
	_, _ = m.CompleteRetrieve("A", pa, "OUT1")
	put(t, m, "D")
	open := []*storagejob.Job{
		job("r2", storagejob.Retrieve, storagejob.Queued, "B", "OUT1", 2),
		job("r3", storagejob.Retrieve, storagejob.Queued, "D", "OUT9", 3),
		job("r4", storagejob.Retrieve, storagejob.Queued, "D", "OUT1", 4),
	}
	expect(t, scheduling.Next(m, idle(), open), scheduling.Dispatch, "r3")
	expect(t, scheduling.Next(m, idle(), []*storagejob.Job{open[0], open[2]}), scheduling.None, "")
}

func TestAHeldUnitDispatchesAgainOnceReportedIdle(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	open := []*storagejob.Job{job("j1", storagejob.Store, storagejob.Queued, "C1", "IN1", 1)}
	u := idle()
	u.Report(equipment.Held, t0, t0)
	expect(t, scheduling.Next(m, u, open), scheduling.None, "")
	u.Report(equipment.Idle, t0.Add(time.Second), t0)
	expect(t, scheduling.Next(m, u, open), scheduling.Dispatch, "j1")
}

func TestARetrieveFromABlockedPositionFailsWithAMismatch(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	p := put(t, m, "C1")
	m.Block(p, storagemap.Block{ID: "b1", StorageJobID: "sj-1", Reason: "CONTAINER_NOT_AT_POSITION", BlockedAt: t0})
	d := scheduling.Next(m, idle(), []*storagejob.Job{job("r", storagejob.Retrieve, storagejob.Queued, "C1", "OUT1", 1)})
	expect(t, d, scheduling.Fail, "r")
	if d.Reason != storagejob.ReasonStorageMapMismatch {
		t.Fatalf("reason = %s, want STORAGE_MAP_MISMATCH", d.Reason)
	}
}

func TestARetrieveBehindABlockedFrontWaitsAndKeepsItsPortInOrder(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	p := put(t, m, "C1")
	if p.Depth != 2 {
		t.Fatalf("a SLOW store lands at the back, got %s", p)
	}
	q := put(t, m, "C2")
	m.Block(p.Front(), storagemap.Block{ID: "b1", StorageJobID: "sj-1", Reason: "POSITION_BLOCKED", BlockedAt: t0})
	open := []*storagejob.Job{
		job("r1", storagejob.Retrieve, storagejob.Queued, "C1", "OUT1", 1),
		job("r2", storagejob.Retrieve, storagejob.Queued, "C2", "OUT1", 2),
		job("r3", storagejob.Retrieve, storagejob.Queued, "C2", "OUT9", 3),
	}
	// r1 is unreachable: it stays queued, r2 to the same port may not overtake it (invariant 4),
	// a retrieve to another port runs.
	expect(t, scheduling.Next(m, idle(), open), scheduling.Dispatch, "r3")
	expect(t, scheduling.Next(m, idle(), open[:2]), scheduling.None, "")
	if _, err := m.Release("b1"); err != nil {
		t.Fatal(err)
	}
	expect(t, scheduling.Next(m, idle(), open[:2]), scheduling.Dispatch, "r1")
	_ = q
}

// One blocked front stalls the port in order (invariant 4) until the block is released; every
// pass reports the port as waiting on that block, busy unit or not, so the stall is visible.
func TestAPortStalledBehindABlockedFrontIsReportedWaitingOnTheBlock(t *testing.T) {
	l := layout.Layout{ID: "ASRS1", Aisles: 1, Levels: 4, Slots: 10, DoubleDeep: true, Cost: layout.Cost{PerLevel: 1, PerSlot: 1},
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput}}}
	m := storagemap.New(l, 1)
	p := put(t, m, "C0")
	if p.Depth != 2 {
		t.Fatalf("want a back, got %s", p)
	}
	m.Block(p.Front(), storagemap.Block{ID: "b1", StorageJobID: "sj-x", Reason: "POSITION_BLOCKED", BlockedAt: t0})
	open := []*storagejob.Job{job("r0", storagejob.Retrieve, storagejob.Queued, "C0", "OUT1", 0)}
	for i := 1; i <= 30; i++ {
		c := "C" + strconv.Itoa(i)
		put(t, m, c)
		open = append(open, job("r"+strconv.Itoa(i), storagejob.Retrieve, storagejob.Queued, c, "OUT1", int64(i)))
	}
	want := []scheduling.Wait{{PortID: "OUT1", BlockID: "b1"}}
	for k := 0; k < 3; k++ {
		d := scheduling.Next(m, idle(), open)
		expect(t, d, scheduling.None, "")
		if !reflect.DeepEqual(d.Waiting, want) {
			t.Fatalf("pass %d: Waiting = %+v, want %+v", k, d.Waiting, want)
		}
	}
	busy := idle()
	_ = busy.Assign("j0")
	if d := scheduling.Next(m, busy, open); !reflect.DeepEqual(d.Waiting, want) {
		t.Fatalf("a busy unit: Waiting = %+v, want %+v", d.Waiting, want)
	}
	if _, err := m.Release("b1"); err != nil {
		t.Fatal(err)
	}
	d := scheduling.Next(m, idle(), open)
	expect(t, d, scheduling.Dispatch, "r0")
	if len(d.Waiting) != 0 {
		t.Fatalf("after the release: Waiting = %+v, want none", d.Waiting)
	}
}
