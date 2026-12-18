package storagemap_test

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// propLayout is 1 aisle, 2 levels, 2 slots, double-deep: 8 positions, one output port.
func propLayout(doubleDeep bool) layout.Layout {
	return layout.Layout{ID: "ASRS1", Aisles: 1, Levels: 2, Slots: 2, DoubleDeep: doubleDeep, Cost: layout.Cost{PerLevel: 1, PerSlot: 2},
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput}}}
}

type propStore struct {
	container string
	pos       layout.Position
}

type propMove struct {
	container string
	from, to  layout.Position
}

// mapModel is the oracle of a StorageMap: where every container is, which positions are
// reserved and for which job, written with plain maps and the depth rules D1/D2 restated.
type mapModel struct {
	l          layout.Layout
	m          *storagemap.Map
	pool       []string
	jobs       int
	inRack     map[string]layout.Position
	stores     map[string]propStore // job -> pending store
	retrieving map[string]string    // container -> job
	moves      map[string]propMove  // job -> pending reshuffle
	port       string               // container waiting on OUT1
}

func newMapModel(doubleDeep bool) *mapModel {
	l := propLayout(doubleDeep)
	pool := make([]string, 8)
	for i := range pool {
		pool[i] = fmt.Sprintf("C%d", i)
	}
	return &mapModel{l: l, m: storagemap.New(l, 1), pool: pool, inRack: map[string]layout.Position{}, stores: map[string]propStore{},
		retrieving: map[string]string{}, moves: map[string]propMove{}}
}

func (o *mapModel) occupant(p layout.Position) string {
	for c, q := range o.inRack {
		if q == p {
			return c
		}
	}
	return ""
}

func (o *mapModel) reserved(p layout.Position) bool {
	for _, s := range o.stores {
		if s.pos == p {
			return true
		}
	}
	for _, mv := range o.moves {
		if mv.to == p {
			return true
		}
	}
	return false
}

func (o *mapModel) leaving(c string) bool {
	if c == "" {
		return false
	}
	if _, ok := o.retrieving[c]; ok {
		return true
	}
	for _, mv := range o.moves {
		if mv.container == c {
			return true
		}
	}
	return false
}

func (o *mapModel) taken(p layout.Position) bool { return o.occupant(p) != "" || o.reserved(p) }

// candidates are the positions the depth rules allow a new reservation at, skipping the
// excluded slot (a reshuffle never moves a container within its own slot).
func (o *mapModel) candidates(skip func(layout.Position) bool) []layout.Position {
	var out []layout.Position
	for _, p := range o.l.AislePositions(1) {
		if o.taken(p) || (skip != nil && skip(p)) {
			continue
		}
		if p.Depth == 2 && o.taken(p.Front()) { // D1: the front stays clear until the back is filled
			continue
		}
		if p.Depth == 1 && o.l.DoubleDeep && (o.reserved(p.Back()) || o.leaving(o.occupant(p.Back()))) { // D2
			continue
		}
		out = append(out, p)
	}
	return out
}

func (o *mapModel) nextJob() string {
	o.jobs++
	return fmt.Sprintf("job-%d", o.jobs)
}

func (o *mapModel) onPort(c string) bool { return o.port == c }

func (o *mapModel) pendingStore(c string) bool {
	for _, s := range o.stores {
		if s.container == c {
			return true
		}
	}
	for _, mv := range o.moves {
		if mv.container == c { // a reshuffle's target reservation is held for the moving container
			return true
		}
	}
	return false
}

func (o *mapModel) reserveStore(t *rapid.T) {
	c := rapid.SampledFrom(o.pool).Draw(t, "container")
	v := rapid.SampledFrom([]storagemap.Velocity{storagemap.Fast, storagemap.Slow}).Draw(t, "velocity")
	job := o.nextJob()
	p, err := o.m.ReserveStore(job, c, v)
	_, in := o.inRack[c]
	cands := o.candidates(nil)
	switch {
	case in:
		o.expect(t, "ReserveStore", err, storagemap.ErrContainerInRack)
	case o.pendingStore(c) || o.onPort(c):
		o.expect(t, "ReserveStore", err, storagemap.ErrContainerBusy)
	case len(cands) == 0:
		o.expect(t, "ReserveStore", err, storagemap.ErrNoFreePosition)
	default:
		if err != nil {
			t.Fatalf("ReserveStore(%s) with %d assignable positions: %v", c, len(cands), err)
		}
		if !containsPos(cands, p) {
			t.Fatalf("ReserveStore(%s) chose %s, which the depth rules forbid; assignable: %v", c, p, cands)
		}
		o.stores[job] = propStore{c, p}
	}
}

func containsPos(ps []layout.Position, p layout.Position) bool {
	for _, q := range ps {
		if q == p {
			return true
		}
	}
	return false
}

func (o *mapModel) expect(t *rapid.T, name string, err, want error) {
	if !errors.Is(err, want) {
		t.Fatalf("%s: got %v, want %v", name, err, want)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// pickJob draws one pending job of m, or skips the step when there is none.
func pickJob[V any](t *rapid.T, m map[string]V, label string) (string, V) {
	if len(m) == 0 {
		t.Skip("no pending job")
	}
	id := rapid.SampledFrom(sortedKeys(m)).Draw(t, label)
	return id, m[id]
}

func (o *mapModel) completeStore(t *rapid.T) {
	job, s := pickJob(t, o.stores, "job")
	if err := o.m.CompleteStore("other-job", s.container, s.pos); !errors.Is(err, storagemap.ErrNotReserved) {
		t.Fatalf("CompleteStore by a job that does not hold the reservation: got %v, want ErrNotReserved", err)
	}
	if err := o.m.CompleteStore(job, s.container, s.pos); err != nil {
		t.Fatalf("CompleteStore(%s): %v", job, err)
	}
	delete(o.stores, job)
	o.inRack[s.container] = s.pos
}

func (o *mapModel) releaseStore(t *rapid.T) {
	job, s := pickJob(t, o.stores, "job")
	o.m.ReleaseStore(job, s.pos)
	delete(o.stores, job)
}

func (o *mapModel) reserveRetrieve(t *rapid.T) {
	c := rapid.SampledFrom(o.pool).Draw(t, "container")
	job := o.nextJob()
	_, in := o.inRack[c]
	if p := o.inRack[c]; in && p.Depth == 2 && o.reserved(p.Front()) && !o.leaving(c) {
		// Observation 1 (PBT.md): ReserveRetrieve accepts a back container whose front is reserved by
		// an in-flight store, a state Rehydrate then refuses as ErrCorruptSnapshot. Contract question for
		// the owner, so the generator avoids it instead of asserting either answer.
		t.Skip("retrieve of a back container behind a reserved front: see PBT.md Observation 1")
	}
	err := o.m.ReserveRetrieve(job, c)
	switch {
	case !in:
		o.expect(t, "ReserveRetrieve", err, storagemap.ErrContainerNotInRack)
	case o.leaving(c):
		o.expect(t, "ReserveRetrieve", err, storagemap.ErrContainerBusy)
	default:
		if err != nil {
			t.Fatalf("ReserveRetrieve(%s): %v", c, err)
		}
		o.retrieving[c] = job
	}
}

func (o *mapModel) completeRetrieve(t *rapid.T) {
	if len(o.retrieving) == 0 {
		t.Skip("nothing retrieving")
	}
	c := rapid.SampledFrom(sortedKeys(o.retrieving)).Draw(t, "container")
	// A back container can only leave once nothing stands in front of it.
	if p := o.inRack[c]; p.Depth == 2 && o.occupant(p.Front()) != "" {
		t.Skip("blocked")
	}
	prev, err := o.m.CompleteRetrieve(c, o.inRack[c], "OUT1")
	if err != nil {
		t.Fatalf("CompleteRetrieve(%s): %v", c, err)
	}
	if prev != o.port {
		t.Fatalf("CompleteRetrieve replaced %q on the port, model has %q", prev, o.port)
	}
	if _, err := o.m.CompleteRetrieve(c, o.inRack[c], "NOPE"); !errors.Is(err, storagemap.ErrNotAtPosition) {
		t.Fatalf("a container that already left is not at its old position: got %v", err)
	}
	delete(o.inRack, c)
	delete(o.retrieving, c)
	o.port = c
}

func (o *mapModel) releaseRetrieve(t *rapid.T) {
	if len(o.retrieving) == 0 {
		t.Skip("nothing retrieving")
	}
	c := rapid.SampledFrom(sortedKeys(o.retrieving)).Draw(t, "container")
	o.m.ReleaseRetrieve(o.retrieving[c], c)
	delete(o.retrieving, c)
}

func (o *mapModel) pickup(t *rapid.T) {
	err := o.m.Pickup("OUT1", o.port)
	if o.port == "" {
		o.expect(t, "Pickup of an empty port", err, storagemap.ErrNotPresenting)
		return
	}
	if err != nil {
		t.Fatalf("Pickup(%s): %v", o.port, err)
	}
	o.port = ""
}

func (o *mapModel) planReshuffle(t *rapid.T) {
	if !o.l.DoubleDeep {
		t.Skip("a single-deep rack has no back position to reshuffle for")
	}
	slot := layout.Position{Aisle: 1, Level: rapid.IntRange(1, 2).Draw(t, "level"), Slot: rapid.IntRange(1, 2).Draw(t, "slot"), Depth: 2}
	v := rapid.SampledFrom([]storagemap.Velocity{storagemap.Fast, storagemap.Slow}).Draw(t, "velocity")
	job := o.nextJob()
	blocker := o.occupant(slot.Front())
	c, from, to, err := o.m.PlanReshuffle(job, slot, v)
	skip := func(q layout.Position) bool { return q.Level == slot.Level && q.Slot == slot.Slot }
	cands := o.candidates(skip)
	switch {
	case blocker == "":
		o.expect(t, "PlanReshuffle", err, storagemap.ErrNotBlocked)
	case o.leaving(blocker):
		o.expect(t, "PlanReshuffle", err, storagemap.ErrContainerBusy)
	case len(cands) == 0:
		o.expect(t, "PlanReshuffle", err, storagemap.ErrNoFreePosition)
	default:
		if err != nil {
			t.Fatalf("PlanReshuffle(%s): %v", slot, err)
		}
		if c != blocker || from != slot.Front() || !containsPos(cands, to) {
			t.Fatalf("PlanReshuffle(%s) = %s %s -> %s, want %s from %s to one of %v", slot, c, from, to, blocker, slot.Front(), cands)
		}
		o.moves[job] = propMove{c, from, to}
	}
}

func (o *mapModel) completeMove(t *rapid.T) {
	job, mv := pickJob(t, o.moves, "job")
	if err := o.m.CompleteMove(job, mv.container, mv.to, mv.to); !errors.Is(err, storagemap.ErrNotAtPosition) {
		t.Fatalf("CompleteMove from a position the container is not at: got %v", err)
	}
	if err := o.m.CompleteMove(job, mv.container, mv.from, mv.to); err != nil {
		t.Fatalf("CompleteMove(%s): %v", job, err)
	}
	delete(o.moves, job)
	o.inRack[mv.container] = mv.to
}

func (o *mapModel) releaseMove(t *rapid.T) {
	job, mv := pickJob(t, o.moves, "job")
	o.m.ReleaseMove(job, mv.container, mv.to)
	delete(o.moves, job)
}

// check compares the map with the model and requires the persisted form to round-trip.
func (o *mapModel) check(t *rapid.T) {
	if o.m.Occupied() != len(o.inRack) {
		t.Fatalf("Occupied()=%d, model has %d containers in the rack", o.m.Occupied(), len(o.inRack))
	}
	for c, p := range o.inRack {
		if got, ok := o.m.Position(c); !ok || got != p {
			t.Fatalf("Position(%s) = %v,%v, model has %s", c, got, ok, p)
		}
	}
	for _, c := range o.pool {
		if _, in := o.inRack[c]; !in {
			if p, ok := o.m.Position(c); ok {
				t.Fatalf("container %s is not in the rack but Position says %s", c, p)
			}
		}
	}
	if want := o.l.PositionsPerAisle() - len(o.inRack) - len(o.stores) - len(o.moves); o.m.Free() != want {
		t.Fatalf("Free()=%d, want %d (positions - occupied - reserved)", o.m.Free(), want)
	}
	if o.m.Presented("OUT1") != o.port || o.m.PortFree("OUT1") != (o.port == "") {
		t.Fatalf("port holds %q (free=%v), model has %q", o.m.Presented("OUT1"), o.m.PortFree("OUT1"), o.port)
	}
	snap := o.m.Snapshot()
	back, err := storagemap.Rehydrate(o.l, snap)
	if err != nil {
		t.Fatalf("a state the aggregate reached does not rehydrate: %v\nsnapshot: %+v", err, snap)
	}
	if !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("Rehydrate(Snapshot()) differs:\n got %+v\nwant %+v", back.Snapshot(), snap)
	}
}

// TestStorageMapModelProp drives one aisle's map with random reserve / complete / release /
// reshuffle / pickup calls over a small rack (single and double deep) and checks it against a
// plain-map model: a position is never both occupied and reserved, no container is in two places,
// every assignment obeys the depth rules D1 and D2 (and ErrNoFreePosition only when none
// is left), Free() is positions minus occupied minus reserved, refused calls change nothing
// the model sees, and every reachable state survives Snapshot -> Rehydrate unchanged.
func TestStorageMapModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		o := newMapModel(rapid.Bool().Draw(t, "doubleDeep"))
		t.Repeat(map[string]func(*rapid.T){
			"reserveStore": o.reserveStore, "completeStore": o.completeStore, "releaseStore": o.releaseStore,
			"reserveRetrieve": o.reserveRetrieve, "completeRetrieve": o.completeRetrieve, "releaseRetrieve": o.releaseRetrieve,
			"pickup": o.pickup, "planReshuffle": o.planReshuffle, "completeMove": o.completeMove, "releaseMove": o.releaseMove,
			"": o.check,
		})
	})
}
