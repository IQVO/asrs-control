package scheduling_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/domain/equipment"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/scheduling"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

func propLayout() layout.Layout {
	return layout.Layout{ID: "ASRS1", Aisles: 1, Levels: 2, Slots: 2, DoubleDeep: true, Cost: layout.Cost{PerLevel: 1, PerSlot: 1},
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput}, {ID: "OUT2", Aisle: 1, Kind: layout.PortOutput}}}
}

// propAisle is a random aisle: some containers stored, maybe a blocked position or a container on a port, a unit
// that is idle, busy or held, and the open jobs in acceptance order.
type propAisle struct {
	m    *storagemap.Map
	u    *equipment.Unit
	open []*storagejob.Job
}

func drawAisle(t *rapid.T) propAisle {
	l := propLayout()
	m := storagemap.New(l, 1)
	want := rapid.IntRange(0, 6).Draw(t, "stored")
	n := 0
	for i := 0; i < want; i++ {
		c := fmt.Sprintf("C%d", i)
		p, err := m.ReserveStore("s-"+c, c, rapid.SampledFrom([]storagemap.Velocity{storagemap.Fast, storagemap.Slow}).Draw(t, "velocity"))
		if errors.Is(err, storagemap.ErrNoFreePosition) {
			break // FAST stores fill the fronts, which leaves no assignable back position
		}
		if err != nil {
			t.Fatalf("store %s: %v", c, err)
		}
		n++
		if err := m.CompleteStore("s-"+c, c, p); err != nil {
			t.Fatal(err)
		}
	}
	if rapid.Bool().Draw(t, "block") {
		ps := l.AislePositions(1)
		m.Block(ps[rapid.IntRange(0, len(ps)-1).Draw(t, "blockAt")], storagemap.Block{ID: "blk-1", StorageJobID: "sj-0", Reason: "POSITION_OCCUPIED"})
	}
	u := equipment.New("ASRS1", "A1", 1, propT0)
	switch rapid.IntRange(0, 2).Draw(t, "unit") {
	case 1:
		_ = u.Assign("busy-job")
	case 2:
		u.Report(equipment.Held, propT0, propT0)
	}
	return propAisle{m: m, u: u, open: drawOpenJobs(t, n)}
}

func drawOpenJobs(t *rapid.T, stored int) []*storagejob.Job {
	var open []*storagejob.Job
	for i, k := range rapid.SliceOfN(rapid.SampledFrom([]storagejob.Kind{storagejob.Store, storagejob.Retrieve, storagejob.Reshuffle}), 0, 6).Draw(t, "kinds") {
		id := fmt.Sprintf("j%d", i)
		s := storagejob.State{ID: id, AsrsID: "ASRS1", Aisle: 1, Kind: k, Status: storagejob.Queued, Seq: int64(i + 1), AcceptedAt: propT0,
			ContainerID: fmt.Sprintf("C%d", rapid.IntRange(0, max(stored, 1)).Draw(t, "container"))}
		switch k {
		case storagejob.Store:
			s.PortID, s.To = "IN1", layout.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}
		case storagejob.Retrieve:
			s.PortID = rapid.SampledFrom([]string{"OUT1", "OUT2"}).Draw(t, "port")
			s.Status = rapid.SampledFrom([]storagejob.Status{storagejob.Queued, storagejob.Queued, storagejob.AwaitingArrival}).Draw(t, "status")
		default:
			s.ParentID, s.From, s.To = "p", layout.Position{Aisle: 1, Level: 1, Slot: 2, Depth: 1}, layout.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}
		}
		open = append(open, storagejob.Rehydrate(s))
	}
	return open
}

var propT0 = t0

// TestNextDecisionProp: for any aisle state, Next is a pure function that obeys the scheduling rules (ADR 0002): a busy
// or HELD unit does nothing; only a QUEUED open job is ever picked; a queued reshuffle goes before everything; a
// retrieve is dispatched only to a free port nothing awaiting arrival holds, and never ahead of an earlier queued
// retrieve to the same port (invariant 4); a reshuffle is asked for only to clear a container in front of the
// retrieve's back position; a FAIL is only a storage map mismatch.
func TestNextDecisionProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := drawAisle(t)
		before := a.m.Snapshot()
		d := scheduling.Next(a.m, a.u, a.open)
		if !reflect.DeepEqual(a.m.Snapshot(), before) {
			t.Fatal("Next changed the storage map")
		}
		if again := scheduling.Next(a.m, a.u, a.open); !reflect.DeepEqual(again, d) {
			t.Fatalf("Next is not deterministic: %+v then %+v", d, again)
		}
		if a.u.Busy() || !a.u.Available() {
			if d.Action != scheduling.None || d.Job != nil {
				t.Fatalf("a busy or HELD unit was given %s of %s", d.Action, d.Job.ID())
			}
			return
		}
		if d.Action == scheduling.None {
			if d.Job != nil {
				t.Fatalf("no action but job %s", d.Job.ID())
			}
			return
		}
		checkDecision(t, a, d)
	})
}

func checkDecision(t *rapid.T, a propAisle, d scheduling.Decision) {
	if d.Job == nil || d.Job.Status() != storagejob.Queued || !containsJob(a.open, d.Job) {
		t.Fatalf("%s picked %v, which is not a queued open job", d.Action, d.Job)
	}
	if j := firstQueuedReshuffle(a.open); j != nil {
		if d.Job != j || d.Action != scheduling.Dispatch {
			t.Fatalf("queued reshuffle %s must be dispatched first, got %s of %s", j.ID(), d.Action, d.Job.ID())
		}
		return
	}
	switch d.Action {
	case scheduling.Dispatch:
		if d.Job.Kind() == storagejob.Retrieve {
			checkRetrieveDispatch(t, a, d.Job)
		}
	case scheduling.Reshuffle:
		checkReshuffleAsked(t, a, d)
	case scheduling.Fail:
		if d.Reason != storagejob.ReasonStorageMapMismatch || d.Job.Kind() != storagejob.Retrieve {
			t.Fatalf("FAIL of %s %s with reason %s", d.Job.Kind(), d.Job.ID(), d.Reason)
		}
	default:
		t.Fatalf("unknown action %q", d.Action)
	}
}

func firstQueuedReshuffle(open []*storagejob.Job) *storagejob.Job {
	for _, j := range open {
		if j.Kind() == storagejob.Reshuffle && j.Status() == storagejob.Queued {
			return j
		}
	}
	return nil
}

func checkReshuffleAsked(t *rapid.T, a propAisle, d scheduling.Decision) {
	if d.Job.Kind() != storagejob.Retrieve {
		t.Fatalf("a %s asked for a reshuffle", d.Job.Kind())
	}
	if blocker, ok := a.m.Blocker(d.Blocked); !ok || blocker == "" || d.Blocked != mustPos(t, a.m, d.Job.ContainerID()) {
		t.Fatalf("reshuffle asked for blocked position %s of %s, which nothing blocks", d.Blocked, d.Job.ContainerID())
	}
}

func mustPos(t *rapid.T, m *storagemap.Map, c string) layout.Position {
	p, ok := m.Position(c)
	if !ok {
		t.Fatalf("container %s is not in the rack", c)
	}
	return p
}

func checkRetrieveDispatch(t *rapid.T, a propAisle, j *storagejob.Job) {
	if !a.m.PortFree(j.PortID()) {
		t.Fatalf("retrieve %s dispatched to port %s that holds %q", j.ID(), j.PortID(), a.m.Presented(j.PortID()))
	}
	if _, in := a.m.Position(j.ContainerID()); !in {
		t.Fatalf("retrieve %s dispatched for container %s that is not in the rack", j.ID(), j.ContainerID())
	}
	for _, o := range a.open {
		if o.Kind() != storagejob.Retrieve || o.PortID() != j.PortID() || o == j {
			continue
		}
		if o.Status() == storagejob.AwaitingArrival {
			t.Fatalf("retrieve %s dispatched to port %s still held by %s", j.ID(), j.PortID(), o.ID())
		}
		if o.Status() == storagejob.Queued && o.Seq() < j.Seq() {
			t.Fatalf("retrieve %s overtook %s to port %s", j.ID(), o.ID(), j.PortID())
		}
	}
}

func containsJob(js []*storagejob.Job, j *storagejob.Job) bool {
	for _, o := range js {
		if o == j {
			return true
		}
	}
	return false
}
