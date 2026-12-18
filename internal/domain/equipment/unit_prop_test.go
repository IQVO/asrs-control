package equipment

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"
)

var propAt = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

// unitModel is the oracle of a unit: at most one current job (invariant 3), the PackML state as last reported.
type unitModel struct {
	u     *Unit
	job   string
	state State
}

var propJobIDs = []string{"", "j1", "j2"}

func (m *unitModel) assign(t *rapid.T) {
	id := rapid.SampledFrom(propJobIDs).Draw(t, "job")
	err := m.u.Assign(id)
	if m.job != "" || id == "" {
		if !errors.Is(err, ErrUnitBusy) {
			t.Fatalf("Assign(%q) with job %q: got %v, want ErrUnitBusy", id, m.job, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Assign(%q) on a free unit: %v", id, err)
	}
	m.job = id
}

func (m *unitModel) release(t *rapid.T) {
	id := rapid.SampledFrom(propJobIDs).Draw(t, "job")
	ok := m.u.Release(id)
	if want := id != "" && id == m.job; ok != want {
		t.Fatalf("Release(%q) with job %q = %v, want %v", id, m.job, ok, want)
	}
	if ok {
		m.job = ""
	}
}

func (m *unitModel) report(t *rapid.T) {
	s := rapid.SampledFrom([]State{Idle, Execute, Held}).Draw(t, "state")
	ev, changed := m.u.Report(s, propAt, propAt)
	if changed != (s != m.state) {
		t.Fatalf("Report(%s) from %s: changed=%v", s, m.state, changed)
	}
	if changed && (ev.State != s || ev.Previous != m.state) {
		t.Fatalf("event %s -> %s, want %s -> %s", ev.Previous, ev.State, m.state, s)
	}
	m.state = s
}

func (m *unitModel) check(t *rapid.T) {
	u := m.u
	if u.CurrentJob() != m.job || u.Busy() != (m.job != "") || u.State() != m.state || u.Available() != (m.state != Held) {
		t.Fatalf("unit job=%q busy=%v state=%s available=%v, model job=%q state=%s", u.CurrentJob(), u.Busy(), u.State(), u.Available(), m.job, m.state)
	}
	if got := Rehydrate(u.Snapshot()).Snapshot(); got != u.Snapshot() {
		t.Fatalf("Rehydrate(Snapshot()) = %+v, want %+v", got, u.Snapshot())
	}
}

// TestUnitModelProp: one job at a time (invariant 3), only the job's own id releases it, a UNIT_STATE event is raised
// exactly when the state changes, and a unit rebuilt from its snapshot is the same unit.
func TestUnitModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := &unitModel{u: New("ASRS1", "A1", 1, propAt), state: Idle}
		t.Repeat(map[string]func(*rapid.T){"assign": m.assign, "release": m.release, "report": m.report, "": m.check})
	})
}

// FuzzParseState: any string is parsed without panicking; only IDLE, EXECUTE and HELD are accepted (protocol v1) and
// everything else wraps ErrUnknownState.
func FuzzParseState(f *testing.F) {
	for _, s := range []string{"IDLE", "EXECUTE", "HELD", "SUSPENDED", "STOPPED", "ABORTED", "", "idle", "IDLE "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		st, err := ParseState(s)
		if err != nil {
			if !errors.Is(err, ErrUnknownState) || st != "" {
				t.Fatalf("ParseState(%q) = %q, %v", s, st, err)
			}
			return
		}
		if string(st) != s || (st != Idle && st != Execute && st != Held) {
			t.Fatalf("ParseState(%q) = %q", s, st)
		}
	})
}
