package storagemap_test

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

var smT0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

type smStore struct {
	c   string
	pos layout.Position
}

type smMove struct {
	c        string
	from, to layout.Position
}

// smModel is the oracle of one aisle's StorageMap, kept in plain maps: where each container is,
// which store and reshuffle jobs hold which reservation, which containers are being retrieved,
// what waits on the aisle's output port, and which positions a PositionBlock took out of use. The
// depth rules D1/D2, the assignment order of ADR 0002 (preferred depth, then travel cost, then the
// lower level, then the lower slot) and the free count are restated from the spec; the travel cost
// is the model's own PerLevel*level + PerSlot*slot.
type smModel struct {
	m                 *storagemap.Map
	cov               *modelCoverage
	l                 layout.Layout
	perLevel, perSlot float64
	pool              []string
	jobs              int
	inRack            map[string]layout.Position
	stores            map[string]smStore // job -> pending store
	retrieving        map[string]string  // container -> retrieve job
	moves             map[string]smMove  // job -> pending reshuffle
	port              string             // container waiting on OUT1 ("" = free)
	blocks            map[layout.Position]storagemap.Block
}

func newSMModel(t *rapid.T, cov *modelCoverage) *smModel {
	cost := rapid.SampledFrom([]layout.Cost{{PerLevel: 1, PerSlot: 2}, {PerLevel: 1, PerSlot: 1}, {}}).Draw(t, "cost")
	l := layout.Layout{ID: "ASRS1", Aisles: 2, Levels: rapid.SampledFrom([]int{1, 1, 2}).Draw(t, "levels"), Slots: 2,
		DoubleDeep: rapid.IntRange(0, 3).Draw(t, "deep") > 0, Cost: cost,
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput},
			{ID: "IN2", Aisle: 2, Kind: layout.PortInput}, {ID: "OUT2", Aisle: 2, Kind: layout.PortOutput}}}
	o := &smModel{m: storagemap.New(l, 1), cov: cov, l: l, perLevel: cost.PerLevel, perSlot: cost.PerSlot,
		inRack: map[string]layout.Position{}, stores: map[string]smStore{}, retrieving: map[string]string{},
		moves: map[string]smMove{}, blocks: map[layout.Position]storagemap.Block{}}
	for i := range 6 {
		o.pool = append(o.pool, fmt.Sprintf("C%d", i))
	}
	return o
}

func (o *smModel) depths() int {
	if o.l.DoubleDeep {
		return 2
	}
	return 1
}

// positions is every rack position of aisle 1.
func (o *smModel) positions() []layout.Position {
	var out []layout.Position
	for lv := 1; lv <= o.l.Levels; lv++ {
		for s := 1; s <= 2; s++ {
			for d := 1; d <= o.depths(); d++ {
				out = append(out, layout.Position{Aisle: 1, Level: lv, Slot: s, Depth: d})
			}
		}
	}
	return out
}

func (o *smModel) inAisle(p layout.Position) bool {
	return p.Aisle == 1 && p.Level >= 1 && p.Level <= o.l.Levels && p.Slot >= 1 && p.Slot <= 2 && p.Depth >= 1 && p.Depth <= o.depths()
}

func (o *smModel) occupant(p layout.Position) string {
	for c, q := range o.inRack {
		if q == p {
			return c
		}
	}
	return ""
}

// reservation is the job holding p and the container it is held for.
func (o *smModel) reservation(p layout.Position) (job, container string) {
	for j, s := range o.stores {
		if s.pos == p {
			return j, s.c
		}
	}
	for j, mv := range o.moves {
		if mv.to == p {
			return j, mv.c
		}
	}
	return "", ""
}

func (o *smModel) reserved(p layout.Position) bool { j, _ := o.reservation(p); return j != "" }

func (o *smModel) taken(p layout.Position) bool { return o.occupant(p) != "" || o.reserved(p) }

func (o *smModel) blocked(p layout.Position) bool { _, ok := o.blocks[p]; return ok }

func (o *smModel) moveOf(c string) (string, bool) {
	for j, mv := range o.moves {
		if mv.c == c {
			return j, true
		}
	}
	return "", false
}

func (o *smModel) leaving(c string) bool {
	if c == "" {
		return false
	}
	_, moving := o.moveOf(c)
	return o.retrieving[c] != "" || moving
}

// held: a reservation is already held for c (its own store, or the target of its reshuffle).
func (o *smModel) held(c string) bool {
	for _, s := range o.stores {
		if s.c == c {
			return true
		}
	}
	_, moving := o.moveOf(c)
	return moving
}

func front(p layout.Position) layout.Position { p.Depth = 1; return p }
func back(p layout.Position) layout.Position  { p.Depth = 2; return p }

// assignable restates invariant 2 and the depth rules: never a taken or blocked position; D1 a
// back only behind a clear, unblocked front; D2 a front never before a reserved back or a back
// container that is leaving.
func (o *smModel) assignable(p layout.Position) bool {
	if o.taken(p) || o.blocked(p) {
		return false
	}
	if p.Depth == 2 {
		return !o.taken(front(p)) && !o.blocked(front(p))
	}
	if !o.l.DoubleDeep {
		return true
	}
	return !o.reserved(back(p)) && !o.leaving(o.occupant(back(p)))
}

// rank is the assignment key of p for velocity v: FAST prefers the front and the cheapest
// position, SLOW the back of a double-deep rack and the dearest; a tie keeps the lower level, then
// the lower slot.
func (o *smModel) rank(v storagemap.Velocity, p layout.Position) [4]float64 {
	pref := 1
	if v == storagemap.Slow && o.l.DoubleDeep {
		pref = 2
	}
	flag := 1.0
	if p.Depth == pref {
		flag = 0
	}
	cost := o.perLevel*float64(p.Level) + o.perSlot*float64(p.Slot)
	if v == storagemap.Slow {
		cost = -cost
	}
	return [4]float64{flag, cost, float64(p.Level), float64(p.Slot)}
}

func lessRank(a, b [4]float64) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// choose is the position the map must assign, by a linear scan over the assignable positions.
func (o *smModel) choose(v storagemap.Velocity, skip func(layout.Position) bool) (layout.Position, bool) {
	var best layout.Position
	var bestRank [4]float64
	found, tie := false, false
	for _, p := range o.positions() {
		if !o.assignable(p) || (skip != nil && skip(p)) {
			continue
		}
		r := o.rank(v, p)
		switch {
		case !found || lessRank(r, bestRank):
			best, bestRank, found, tie = p, r, true, false
		case r[0] == bestRank[0] && r[1] == bestRank[1]:
			tie = true
		}
	}
	if tie {
		o.cov.reached("assign:costTie")
	}
	return best, found
}

// free counts the positions that are neither occupied, reserved nor blocked, and not a back
// behind a blocked front.
func (o *smModel) free() int {
	n := 0
	for _, p := range o.positions() {
		if !o.taken(p) && !o.blocked(p) && (p.Depth != 2 || !o.blocked(front(p))) {
			n++
		}
	}
	return n
}

func (o *smModel) nextJob() string {
	o.jobs++
	return fmt.Sprintf("job-%d", o.jobs)
}

// expect checks an error against the model's prediction (nil = accepted) and labels the outcome.
func (o *smModel) expect(t *rapid.T, name string, err, want error) {
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s: got %v, want %v", name, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s: %v", name, err)
	case want != nil:
		o.cov.reached(name + ":" + want.Error())
	default:
		o.cov.reached(name + ":ok")
	}
}

func (o *smModel) velocity(t *rapid.T) storagemap.Velocity {
	return rapid.SampledFrom([]storagemap.Velocity{storagemap.Fast, storagemap.Slow}).Draw(t, "velocity")
}

func (o *smModel) predictStore(c string, v storagemap.Velocity) (layout.Position, error) {
	if _, in := o.inRack[c]; in {
		return layout.Position{}, storagemap.ErrContainerInRack
	}
	if o.held(c) || (c != "" && o.port == c) {
		return layout.Position{}, storagemap.ErrContainerBusy
	}
	p, ok := o.choose(v, nil)
	if !ok {
		return layout.Position{}, storagemap.ErrNoFreePosition
	}
	return p, nil
}

func (o *smModel) reserveStore(t *rapid.T) {
	o.doReserveStore(t, rapid.SampledFrom(o.pool).Draw(t, "container"), o.velocity(t))
}

func (o *smModel) doReserveStore(t *rapid.T, c string, v storagemap.Velocity) {
	job := o.nextJob()
	want, wantErr := o.predictStore(c, v)
	p, err := o.m.ReserveStore(job, c, v)
	o.expect(t, "reserveStore", err, wantErr)
	if p != want {
		t.Fatalf("ReserveStore(%s, %s) chose %v, the assignment order says %v", c, v, p, want)
	}
	if wantErr == nil {
		o.stores[job] = smStore{c, p}
		if p.Depth == 2 {
			o.cov.reached("reserveStore:back")
		}
	}
}

// pickStore is a pending store, or an unknown job's when there is none.
func (o *smModel) pickStore(t *rapid.T) (string, smStore) {
	if len(o.stores) == 0 {
		return "job-x", smStore{"C0", layout.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}}
	}
	job := rapid.SampledFrom(sortedKeys(o.stores)).Draw(t, "store")
	return job, o.stores[job]
}

// variant breaks one argument of a call: 0 keeps it, 1 an unknown job, 2 an unknown container, 3
// another position.
func (o *smModel) variant(t *rapid.T, job, c string, p layout.Position) (string, string, layout.Position) {
	switch rapid.IntRange(0, 5).Draw(t, "variant") {
	case 3:
		return "job-x", c, p
	case 4:
		return job, "C-x", p
	case 5:
		return job, c, rapid.SampledFrom(o.positions()).Draw(t, "otherPos")
	}
	return job, c, p
}

func (o *smModel) completeStore(t *rapid.T) {
	job, s := o.pickStore(t)
	j, c, to := o.variant(t, job, s.c, s.pos)
	o.doCompleteStore(t, j, c, to)
}

func (o *smModel) doCompleteStore(t *rapid.T, job, c string, to layout.Position) {
	err := o.m.CompleteStore(job, c, to)
	s, ok := o.stores[job]
	if !ok || s.pos != to || s.c != c {
		o.expect(t, "completeStore", err, storagemap.ErrNotReserved)
		return
	}
	o.expect(t, "completeStore", err, nil)
	delete(o.stores, job)
	o.inRack[c] = to
}

func (o *smModel) releaseStore(t *rapid.T) {
	job, s := o.pickStore(t)
	job, _, to := o.variant(t, job, s.c, s.pos)
	o.m.ReleaseStore(job, to)
	if s, ok := o.stores[job]; ok && s.pos == to {
		delete(o.stores, job)
		o.cov.reached("releaseStore:released")
	}
}

// behindReservedFront: a back container whose front a store or reshuffle has reserved cannot be
// retrieved yet (PBT.md Observation 1, fixed): ReserveRetrieve answers ErrContainerBusy, as D2 never
// reserves in front of a leaving container.
func (o *smModel) behindReservedFront(c string) bool {
	p, in := o.inRack[c]
	return in && p.Depth == 2 && o.reserved(front(p))
}

func (o *smModel) reserveRetrieve(t *rapid.T) {
	o.doReserveRetrieve(t, rapid.SampledFrom(append([]string{"C-x"}, o.pool...)).Draw(t, "container"))
}

func (o *smModel) doReserveRetrieve(t *rapid.T, c string) {
	job := o.nextJob()
	err := o.m.ReserveRetrieve(job, c)
	_, in := o.inRack[c]
	switch {
	case !in:
		o.expect(t, "reserveRetrieve", err, storagemap.ErrContainerNotInRack)
	case o.leaving(c), o.behindReservedFront(c):
		o.expect(t, "reserveRetrieve", err, storagemap.ErrContainerBusy)
	default:
		o.expect(t, "reserveRetrieve", err, nil)
		o.retrieving[c] = job
	}
}

// leavable are the retrieving containers the PLC can bring out: a back container only once nothing
// stands in front of it.
func (o *smModel) leavable() []string {
	var out []string
	for _, c := range sortedKeys(o.retrieving) {
		if p := o.inRack[c]; p.Depth != 2 || o.occupant(front(p)) == "" {
			out = append(out, c)
		}
	}
	return out
}

func (o *smModel) completeRetrieve(t *rapid.T) {
	cs := o.leavable()
	if len(cs) == 0 || rapid.IntRange(0, 4).Draw(t, "wrongFrom") == 0 {
		// A container that is not at the given position: refused whatever the port.
		c := rapid.SampledFrom(append([]string{"C-x"}, o.pool...)).Draw(t, "container")
		from := rapid.SampledFrom(o.positions()).Draw(t, "from")
		if o.occupant(from) == c {
			return
		}
		o.doCompleteRetrieve(t, c, from, "OUT1")
		return
	}
	c := rapid.SampledFrom(cs).Draw(t, "container")
	o.doCompleteRetrieve(t, c, o.inRack[c], rapid.SampledFrom([]string{"OUT1", "OUT1", "OUT1", "IN1", "OUT2", "NOPE"}).Draw(t, "port"))
}

func (o *smModel) doCompleteRetrieve(t *rapid.T, c string, from layout.Position, port string) {
	prev, err := o.m.CompleteRetrieve(c, from, port)
	var want error
	switch {
	case o.occupant(from) != c:
		want = storagemap.ErrNotAtPosition
	case port != "OUT1": // an input port, another aisle's output port, or no port at all
		want = storagemap.ErrUnknownPort
	}
	o.expect(t, "completeRetrieve", err, want)
	wantPrev := ""
	if want == nil {
		wantPrev = o.port
	}
	if prev != wantPrev {
		t.Fatalf("CompleteRetrieve(%s) replaced %q on the port, model has %q", c, prev, wantPrev)
	}
	if want != nil {
		return
	}
	if prev != "" {
		o.cov.reached("completeRetrieve:displaced")
	}
	delete(o.inRack, c)
	delete(o.retrieving, c)
	o.port = c
}

func (o *smModel) releaseRetrieve(t *rapid.T) {
	c := rapid.SampledFrom(o.pool).Draw(t, "container")
	job := o.retrieving[c]
	if rapid.IntRange(0, 2).Draw(t, "wrongJob") == 0 {
		job = "job-x"
	}
	o.m.ReleaseRetrieve(job, c)
	if job != "" && o.retrieving[c] == job {
		delete(o.retrieving, c)
		o.cov.reached("releaseRetrieve:released")
	}
}

func (o *smModel) pickup(t *rapid.T) {
	port := rapid.SampledFrom([]string{"OUT1", "OUT1", "OUT1", "IN1", "OUT2"}).Draw(t, "port")
	c := rapid.SampledFrom([]string{o.port, o.port, o.port, "C-x", ""}).Draw(t, "container")
	o.doPickup(t, port, c)
}

func (o *smModel) doPickup(t *rapid.T, port, c string) {
	err := o.m.Pickup(port, c)
	switch {
	case port != "OUT1":
		o.expect(t, "pickup", err, storagemap.ErrUnknownPort)
	case o.port == "" || c != o.port:
		o.expect(t, "pickup", err, storagemap.ErrNotPresenting)
	default:
		o.expect(t, "pickup", err, nil)
		o.port = ""
	}
}

func (o *smModel) planReshuffle(t *rapid.T) {
	depth := 1
	if o.l.DoubleDeep && rapid.IntRange(0, 4).Draw(t, "front") > 0 {
		depth = 2 // Observation 4: a depth-2 query of a single-deep rack is never sent
	}
	p := layout.Position{Aisle: 1, Level: rapid.IntRange(1, o.l.Levels).Draw(t, "level"), Slot: rapid.IntRange(1, 2).Draw(t, "slot"), Depth: depth}
	o.doPlanReshuffle(t, p, o.velocity(t))
}

func (o *smModel) predictReshuffle(p layout.Position, v storagemap.Velocity) (string, layout.Position, error) {
	if p.Depth != 2 || o.occupant(front(p)) == "" {
		return "", layout.Position{}, storagemap.ErrNotBlocked
	}
	c := o.occupant(front(p))
	if o.leaving(c) {
		return "", layout.Position{}, storagemap.ErrContainerBusy
	}
	to, ok := o.choose(v, func(q layout.Position) bool { return q.Level == p.Level && q.Slot == p.Slot })
	if !ok {
		return "", layout.Position{}, storagemap.ErrNoFreePosition
	}
	return c, to, nil
}

func (o *smModel) doPlanReshuffle(t *rapid.T, p layout.Position, v storagemap.Velocity) {
	job := o.nextJob()
	wantC, wantTo, wantErr := o.predictReshuffle(p, v)
	c, from, to, err := o.m.PlanReshuffle(job, p, v)
	o.expect(t, "planReshuffle", err, wantErr)
	wantFrom := layout.Position{}
	if wantErr == nil {
		wantFrom = front(p)
	}
	if c != wantC || from != wantFrom || to != wantTo {
		t.Fatalf("PlanReshuffle(%v, %s) = %q %v -> %v, model %q %v -> %v", p, v, c, from, to, wantC, wantFrom, wantTo)
	}
	if wantErr == nil {
		o.moves[job] = smMove{c, from, to}
	}
}

func (o *smModel) pickMove(t *rapid.T) (string, smMove) {
	if len(o.moves) == 0 {
		p := layout.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}
		return "job-x", smMove{"C0", p, p}
	}
	job := rapid.SampledFrom(sortedKeys(o.moves)).Draw(t, "move")
	return job, o.moves[job]
}

func (o *smModel) completeMove(t *rapid.T) {
	job, mv := o.pickMove(t)
	switch rapid.IntRange(0, 4).Draw(t, "variant") {
	case 0:
		o.doCompleteMove(t, job, mv.c, mv.to, mv.to) // not at the target yet
	case 1:
		o.doCompleteMove(t, "job-x", mv.c, mv.from, mv.to) // another job's reservation
	default:
		o.doCompleteMove(t, job, mv.c, mv.from, mv.to)
	}
}

func (o *smModel) doCompleteMove(t *rapid.T, job, c string, from, to layout.Position) {
	err := o.m.CompleteMove(job, c, from, to)
	rj, rc := o.reservation(to)
	switch {
	case o.occupant(from) != c:
		o.expect(t, "completeMove", err, storagemap.ErrNotAtPosition)
	case rj != job || rc != c:
		o.expect(t, "completeMove", err, storagemap.ErrNotReserved)
	default:
		o.expect(t, "completeMove", err, nil)
		delete(o.moves, job)
		o.inRack[c] = to
	}
}

func (o *smModel) releaseMove(t *rapid.T) {
	job, mv := o.pickMove(t)
	if rapid.IntRange(0, 2).Draw(t, "wrongJob") == 0 {
		job = "job-x"
	}
	o.doReleaseMove(t, job, mv)
}

// doReleaseMove: the reshuffle failed or was cancelled; only its own job lets go.
func (o *smModel) doReleaseMove(_ *rapid.T, job string, mv smMove) {
	o.m.ReleaseMove(job, mv.c, mv.to)
	if cur, ok := o.moves[job]; ok && cur.c == mv.c && cur.to == mv.to {
		delete(o.moves, job)
		o.cov.reached("releaseMove:released")
	}
}

var smBlockIDs = []string{"b1", "b2", "b3"}

func (o *smModel) block(t *rapid.T) {
	p := rapid.SampledFrom(append(o.positions(),
		layout.Position{Aisle: 2, Level: 1, Slot: 1, Depth: 1}, layout.Position{Aisle: 1, Level: 3, Slot: 1, Depth: 1},
		layout.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 3}, layout.Position{})).Draw(t, "pos")
	b := storagemap.Block{ID: rapid.SampledFrom(append([]string{""}, smBlockIDs...)).Draw(t, "id"),
		StorageJobID: rapid.SampledFrom([]string{"sj-9", "sj-9", "sj-9", ""}).Draw(t, "job"),
		Reason:       rapid.SampledFrom([]string{"POSITION_OCCUPIED", "POSITION_OCCUPIED", "POSITION_OCCUPIED", ""}).Draw(t, "reason"),
		BlockedAt:    smT0.Add(time.Duration(rapid.IntRange(0, 2).Draw(t, "minute")) * time.Minute)}
	ok := o.m.Block(p, b)
	want := o.inAisle(p) && b.ID != "" && b.StorageJobID != "" && b.Reason != "" && !o.blocked(p) && !o.hasBlock(b.ID)
	if ok != want {
		t.Fatalf("Block(%v, %+v) = %v, model says %v", p, b, ok, want)
	}
	if want {
		o.blocks[p] = b
		o.cov.reached("block:ok")
		return
	}
	o.cov.reached("block:refused")
}

func (o *smModel) hasBlock(id string) bool {
	for _, b := range o.blocks {
		if b.ID == id {
			return true
		}
	}
	return false
}

func (o *smModel) release(t *rapid.T) {
	id := rapid.SampledFrom(append([]string{"b-unknown"}, smBlockIDs...)).Draw(t, "id")
	got, err := o.m.Release(id)
	for p, b := range o.blocks {
		if b.ID == id {
			o.expect(t, "release", err, nil)
			if got != b {
				t.Fatalf("Release(%s) = %+v, want %+v", id, got, b)
			}
			delete(o.blocks, p)
			return
		}
	}
	o.expect(t, "release", err, storagemap.ErrBlockNotFound)
	if got != (storagemap.Block{}) {
		t.Fatalf("Release(%s) of an unknown block returned %+v", id, got)
	}
}

// observe asks every per-position question about one position.
func (o *smModel) observe(t *rapid.T) {
	p := rapid.SampledFrom(o.positions()).Draw(t, "pos")
	b, isBlocked := o.m.BlockAt(p)
	wantB, wantBlocked := o.blocks[p]
	got := [4]bool{o.m.Blocked(p), isBlocked, o.m.Unreachable(p), o.m.Empty(p)}
	want := [4]bool{wantBlocked, wantBlocked, wantBlocked || (p.Depth == 2 && o.blocked(front(p))), !o.taken(p)}
	if got != want || b != wantB {
		t.Fatalf("%v: Blocked/BlockAt/Unreachable/Empty = %v %+v, model %v %+v", p, got, b, want, wantB)
	}
	c, ok := o.m.Blocker(p)
	wantC := ""
	if p.Depth == 2 {
		wantC = o.occupant(front(p))
	}
	if c != wantC || ok != (wantC != "") {
		t.Fatalf("Blocker(%v) = %q,%v, model %q", p, c, ok, wantC)
	}
}

// happy lists the next commands of the store, retrieve and reshuffle paths (mostly legal; a retrieve
// or reshuffle of a container that is already leaving is the refusal those paths meet).
func (o *smModel) happy(t *rapid.T) []func() {
	var next []func()
	for _, c := range o.pool {
		if _, err := o.predictStore(c, storagemap.Fast); err == nil {
			v := o.velocity(t)
			next = append(next, func() { o.doReserveStore(t, c, v) })
			break
		}
	}
	for _, job := range sortedKeys(o.stores) {
		s := o.stores[job]
		next = append(next, func() { o.doCompleteStore(t, job, s.c, s.pos) })
	}
	for _, job := range sortedKeys(o.moves) {
		mv := o.moves[job]
		complete := func() { o.doCompleteMove(t, job, mv.c, mv.from, mv.to) }
		release := func() { o.doReleaseMove(t, job, mv) }
		next = append(next, complete, complete, release, release)
	}
	for _, c := range o.leavable() {
		next = append(next, func() { o.doCompleteRetrieve(t, c, o.inRack[c], "OUT1") })
	}
	for _, c := range sortedKeys(o.retrieving) {
		next = append(next, func() {
			o.m.ReleaseRetrieve(o.retrieving[c], c)
			delete(o.retrieving, c)
			o.cov.reached("releaseRetrieve:released")
		})
	}
	for _, c := range sortedKeys(o.inRack) {
		next = append(next, func() { o.doReserveRetrieve(t, c) })         // a leaving or boxed-in one is refused (ErrContainerBusy)
		if p := o.inRack[c]; p.Depth == 2 && o.occupant(front(p)) != "" { // a leaving blocker is refused
			plan := func() { o.doPlanReshuffle(t, p, o.velocity(t)) }
			next = append(next, plan, plan, plan) // the rarest journey: weighted
		}
	}
	if o.port != "" {
		next = append(next, func() { o.doPickup(t, "OUT1", o.port) })
	}
	return next
}

// advance runs one legal next command through the same checked methods, so the explicit loop
// reaches the deep states (a full aisle, a reshuffle, a displaced port) at the default 100 checks.
func (o *smModel) advance(t *rapid.T) {
	if next := o.happy(t); len(next) > 0 {
		next[rapid.IntRange(0, len(next)-1).Draw(t, "next")]()
	}
}

// reshuffleJourney plans a reshuffle for a back position behind an occupied front and, checked in
// between, completes or releases it: the reshuffle path is the deepest one and a uniform draw of the
// steps rarely walks it to the end.
func (o *smModel) reshuffleJourney(t *rapid.T) {
	var backs []layout.Position
	for _, p := range o.positions() {
		if p.Depth == 2 && o.occupant(front(p)) != "" {
			backs = append(backs, p)
		}
	}
	if len(backs) == 0 {
		o.advance(t)
		return
	}
	n := len(o.moves)
	o.doPlanReshuffle(t, rapid.SampledFrom(backs).Draw(t, "back"), o.velocity(t))
	if len(o.moves) == n {
		return
	}
	o.check(t)
	job := fmt.Sprintf("job-%d", o.jobs) // the reshuffle just planned
	mv := o.moves[job]
	if rapid.Bool().Draw(t, "complete") {
		o.doCompleteMove(t, job, mv.c, mv.from, mv.to)
		return
	}
	o.doReleaseMove(t, job, mv)
}

// wantSnapshot is the persisted form the model predicts.
func (o *smModel) wantSnapshot() storagemap.Snapshot {
	s := storagemap.Snapshot{Aisle: 1, Occupied: map[layout.Position]string{}, Reserved: map[layout.Position]string{},
		ReservedContainer: map[layout.Position]string{}, Retrieving: map[string]string{}, Moving: map[string]string{},
		Presented: map[string]string{"OUT1": o.port}, Blocked: map[layout.Position]storagemap.Block{}}
	for c, p := range o.inRack {
		s.Occupied[p] = c
	}
	for j, st := range o.stores {
		s.Reserved[st.pos], s.ReservedContainer[st.pos] = j, st.c
	}
	for j, mv := range o.moves {
		s.Reserved[mv.to], s.ReservedContainer[mv.to], s.Moving[mv.c] = j, mv.c, j
	}
	for c, j := range o.retrieving {
		s.Retrieving[c] = j
	}
	for p, b := range o.blocks {
		s.Blocked[p] = b
	}
	return s
}

func (o *smModel) wantBlocks() []storagemap.Block {
	out := make([]storagemap.Block, 0, len(o.blocks))
	for _, b := range o.blocks {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].BlockedAt.Equal(out[j].BlockedAt) {
			return out[i].BlockedAt.Before(out[j].BlockedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// check compares the map with the model and requires the persisted form to round-trip.
func (o *smModel) check(t *rapid.T) {
	if o.m.Aisle() != 1 || o.m.Occupied() != len(o.inRack) || o.m.Free() != o.free() {
		t.Fatalf("Aisle/Occupied/Free = %d/%d/%d, model 1/%d/%d", o.m.Aisle(), o.m.Occupied(), o.m.Free(), len(o.inRack), o.free())
	}
	o.checkContainers(t)
	o.checkPortsAndBlocks(t)
	snap := o.m.Snapshot()
	if want := o.wantSnapshot(); !reflect.DeepEqual(snap, want) {
		t.Fatalf("Snapshot()\n got %+v\nwant %+v", snap, want)
	}
	back, err := storagemap.Rehydrate(o.l, snap)
	if err != nil {
		t.Fatalf("a state the aggregate reached does not rehydrate: %v\nsnapshot: %+v", err, snap)
	}
	if !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("Rehydrate(Snapshot()) differs:\n got %+v\nwant %+v", back.Snapshot(), snap)
	}
}

func (o *smModel) checkContainers(t *rapid.T) {
	for _, c := range append([]string{"C-x"}, o.pool...) {
		p, ok := o.m.Position(c)
		wantP, wantOK := o.inRack[c]
		if p != wantP || ok != wantOK {
			t.Fatalf("Position(%s) = %v,%v, model %v,%v", c, p, ok, wantP, wantOK)
		}
	}
}

func (o *smModel) checkPortsAndBlocks(t *rapid.T) {
	got := [6]any{o.m.Presented("OUT1"), o.m.PortFree("OUT1"), o.m.Presented("OUT2"), o.m.PortFree("OUT2"), o.m.PortFree("IN1"), o.m.Presented("IN1")}
	want := [6]any{o.port, o.port == "", "", false, false, ""}
	if got != want {
		t.Fatalf("ports OUT1/OUT2/IN1 = %v, model %v", got, want)
	}
	for _, id := range append([]string{"b-unknown"}, smBlockIDs...) {
		if o.m.HasBlock(id) != o.hasBlock(id) {
			t.Fatalf("HasBlock(%s) = %v, model %v", id, o.m.HasBlock(id), o.hasBlock(id))
		}
	}
	if got, want := o.m.Blocks(), o.wantBlocks(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Blocks() = %+v, model %+v", got, want)
	}
}

func (o *smModel) labels() []string {
	var out []string
	flags := map[string]bool{"occupied": len(o.inRack) > 0, "storePending": len(o.stores) > 0, "retrieving": len(o.retrieving) > 0,
		"moving": len(o.moves) > 0, "portHeld": o.port != "", "blocked": len(o.blocks) > 0, "noFree": o.free() == 0}
	for _, p := range o.positions() {
		if p.Depth == 2 && o.occupant(p) != "" && o.occupant(front(p)) != "" {
			flags["backBehindFront"] = true
		}
	}
	for k, v := range flags {
		if v {
			out = append(out, k)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// smActions is the weighted menu of the explicit loop: advance is drawn most often so a run of
// 5-80 steps reaches a full aisle and a reshuffle; every other command, legal or not, stays in.
func (o *smModel) smActions() (map[string]func(*rapid.T), []string) {
	acts := map[string]func(*rapid.T){
		"reserveStore": o.reserveStore, "completeStore": o.completeStore, "releaseStore": o.releaseStore,
		"reserveRetrieve": o.reserveRetrieve, "completeRetrieve": o.completeRetrieve, "releaseRetrieve": o.releaseRetrieve,
		"pickup": o.pickup, "planReshuffle": o.planReshuffle, "completeMove": o.completeMove, "releaseMove": o.releaseMove,
		"block": o.block, "release": o.release, "observe": o.observe, "advance": o.advance,
		"reshuffleJourney": o.reshuffleJourney,
	}
	menu := sortedKeys(acts)
	for range 8 {
		menu = append(menu, "advance")
	}
	menu = append(menu, "reshuffleJourney", "reshuffleJourney")
	return acts, menu
}

func runStorageMapModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		o := newSMModel(t, cov)
		acts, menu := o.smActions()
		for name := range acts {
			cov.declare(name)
		}
		o.check(t)
		// An explicit loop, not t.Repeat: a uniform draw over 14 commands rarely fills the aisle or
		// gets a reshuffle to its JOB_DONE in rapid's ~30 steps (PBT.md "Model-based coverage").
		for range rapid.IntRange(5, 80).Draw(t, "steps") {
			name := rapid.SampledFrom(menu).Draw(t, "action")
			acts[name](t)
			cov.ran(name)
			o.check(t)
			cov.reached(o.labels()...)
		}
	})
}

// TestStorageMapModelProp drives one aisle's map (single and double deep, one or two levels, three
// cost weightings) with random reserve / complete / release / reshuffle / pickup / block / release
// calls, legal and illegal, and checks it against a plain-map model: every reservation is exactly
// the position the assignment order predicts (preferred depth, travel cost, lower level, lower slot)
// under the depth rules D1/D2 and the blocks, and ErrNoFreePosition comes only when none is left;
// every refusal is the documented error and changes nothing; the releases undo only their own job;
// a port answers only for its own aisle's output port; Free(), every per-position question, Blocks()
// and the whole Snapshot are what the model predicts; and every reachable state survives
// Snapshot -> Rehydrate unchanged.
func TestStorageMapModelProp(t *testing.T) { runStorageMapModel(t, nil) }

// TestStorageMapModelPropCoverage: at rapid's default 100 checks the generator runs every command
// and reaches a full aisle, a back behind a front, a planned and a completed reshuffle, a displaced
// port container, a cost tie, and every refusal.
func TestStorageMapModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runStorageMapModel(t, cov)
	cov.require(t, "occupied", "storePending", "retrieving", "moving", "portHeld", "blocked", "noFree", "backBehindFront",
		"reserveStore:ok", "reserveStore:back", "reserveStore:"+storagemap.ErrContainerInRack.Error(),
		"reserveStore:"+storagemap.ErrContainerBusy.Error(), "reserveStore:"+storagemap.ErrNoFreePosition.Error(),
		"completeStore:ok", "completeStore:"+storagemap.ErrNotReserved.Error(), "releaseStore:released",
		"reserveRetrieve:ok", "reserveRetrieve:"+storagemap.ErrContainerNotInRack.Error(), "reserveRetrieve:"+storagemap.ErrContainerBusy.Error(),
		"completeRetrieve:ok", "completeRetrieve:displaced", "completeRetrieve:"+storagemap.ErrNotAtPosition.Error(),
		"completeRetrieve:"+storagemap.ErrUnknownPort.Error(), "releaseRetrieve:released",
		"pickup:ok", "pickup:"+storagemap.ErrUnknownPort.Error(), "pickup:"+storagemap.ErrNotPresenting.Error(),
		"planReshuffle:ok", "planReshuffle:"+storagemap.ErrNotBlocked.Error(), "planReshuffle:"+storagemap.ErrContainerBusy.Error(),
		"planReshuffle:"+storagemap.ErrNoFreePosition.Error(),
		"completeMove:ok", "completeMove:"+storagemap.ErrNotAtPosition.Error(), "completeMove:"+storagemap.ErrNotReserved.Error(),
		"releaseMove:released", "block:ok", "block:refused", "release:ok", "release:"+storagemap.ErrBlockNotFound.Error(),
		"assign:costTie")
}
