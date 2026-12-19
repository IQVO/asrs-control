package equipment_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/domain/equipment"
)

var unitT0 = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

// unitModel is the oracle of one aisle's unit, written as plain fields: the job it runs ("" =
// none, invariant 3), the PackML state as last reported and the instant that state began. The
// identity is the constructor's literal arguments, never read back from the aggregate.
type unitModel struct {
	u     *equipment.Unit
	cov   *modelCoverage
	job   string
	state equipment.State
	since time.Time
	now   time.Time
}

// unitView is everything a caller can observe of a unit.
type unitView struct {
	AsrsID, ID, CurrentJob string
	Aisle                  int
	State                  equipment.State
	Busy, Available        bool
	Snapshot               equipment.UnitState
}

func viewOfUnit(u *equipment.Unit) unitView {
	return unitView{AsrsID: u.AsrsID(), ID: u.ID(), CurrentJob: u.CurrentJob(), Aisle: u.Aisle(), State: u.State(),
		Busy: u.Busy(), Available: u.Available(), Snapshot: u.Snapshot()}
}

func (m *unitModel) want() unitView {
	return unitView{AsrsID: "ASRS1", ID: "A3", CurrentJob: m.job, Aisle: 3, State: m.state,
		Busy: m.job != "", Available: m.state != equipment.Held,
		Snapshot: equipment.UnitState{AsrsID: "ASRS1", UnitID: "A3", Aisle: 3, State: m.state, CurrentJob: m.job, Since: m.since}}
}

// unitJobIDs: the empty id, two real ids and one the unit never got.
var unitJobIDs = []string{"", "j1", "j2", "j-unknown"}

func (m *unitModel) assign(t *rapid.T) {
	id := rapid.SampledFrom(unitJobIDs).Draw(t, "job")
	err := m.u.Assign(id)
	if m.job != "" || id == "" { // one job at a time; an empty id is no job
		if !errors.Is(err, equipment.ErrUnitBusy) {
			t.Fatalf("Assign(%q) with job %q: got %v, want ErrUnitBusy", id, m.job, err)
		}
		m.cov.reached("assign:refused")
		return
	}
	if err != nil {
		t.Fatalf("Assign(%q) on a free unit: %v", id, err)
	}
	m.job = id
}

func (m *unitModel) release(t *rapid.T) {
	id := m.job
	if rapid.IntRange(0, 2).Draw(t, "own") == 0 {
		id = rapid.SampledFrom(unitJobIDs).Draw(t, "job")
	}
	ok := m.u.Release(id)
	want := id != "" && id == m.job
	if ok != want {
		t.Fatalf("Release(%q) with job %q = %v, want %v", id, m.job, ok, want)
	}
	if ok {
		m.job = ""
		return
	}
	m.cov.reached("release:refused")
}

func (m *unitModel) report(t *rapid.T) {
	s := rapid.SampledFrom([]equipment.State{equipment.Idle, equipment.Execute, equipment.Held}).Draw(t, "state")
	m.now = m.now.Add(time.Duration(rapid.IntRange(1, 90).Draw(t, "secs")) * time.Second)
	plc := m.now.Add(-time.Duration(rapid.IntRange(0, 5).Draw(t, "plcLag")) * time.Millisecond)
	ev, changed := m.u.Report(s, m.now, plc)
	if s == m.state { // a repeated UNIT_STATE changes nothing and raises nothing
		if changed || ev != (equipment.EquipmentStateChanged{}) {
			t.Fatalf("Report(%s) in %s: changed=%v event=%+v, want no event", s, m.state, changed, ev)
		}
		m.cov.reached("report:unchanged")
		return
	}
	want := equipment.EquipmentStateChanged{AsrsID: "ASRS1", UnitID: "A3", Aisle: 3, State: s, Previous: m.state, At: m.now, PLCTime: plc}
	if !changed || ev != want {
		t.Fatalf("Report(%s) in %s = %+v,%v, want %+v", s, m.state, ev, changed, want)
	}
	m.state, m.since = s, m.now
}

// check compares every getter with the model and requires Rehydrate(Snapshot()) to be the same unit.
func (m *unitModel) check(t *rapid.T) {
	got, want := viewOfUnit(m.u), m.want()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unit\n got %+v\nwant %+v", got, want)
	}
	if back := viewOfUnit(equipment.Rehydrate(m.u.Snapshot())); !reflect.DeepEqual(back, want) {
		t.Fatalf("Rehydrate(Snapshot())\n got %+v\nwant %+v", back, want)
	}
}

func (m *unitModel) labels() []string {
	busy := "free"
	if m.job != "" {
		busy = "busy"
	}
	return []string{string(m.state) + "/" + busy}
}

func runUnitModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		m := &unitModel{u: equipment.New("ASRS1", "A3", 3, unitT0), cov: cov, state: equipment.Idle, since: unitT0, now: unitT0}
		cov.repeat(t, map[string]func(*rapid.T){"assign": m.assign, "release": m.release, "report": m.report}, m.check, m.labels)
	})
}

// TestUnitModelProp: one job at a time (invariant 3: a second Assign, or an empty id, is ErrUnitBusy
// and changes nothing), only the job's own id releases it, a UNIT_STATE raises exactly one
// EquipmentStateChanged (every field as the model predicts) when the state changes and nothing when
// it does not, Since moves only on a change, and a unit rebuilt from its snapshot is the same unit.
func TestUnitModelProp(t *testing.T) { runUnitModel(t, nil) }

// TestUnitModelPropCoverage: the generator reaches every state x busy combination and every
// refusal, at rapid's default 100 checks.
func TestUnitModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runUnitModel(t, cov)
	cov.require(t, "IDLE/free", "IDLE/busy", "EXECUTE/free", "EXECUTE/busy", "HELD/free", "HELD/busy",
		"assign:refused", "release:refused", "report:unchanged")
}
