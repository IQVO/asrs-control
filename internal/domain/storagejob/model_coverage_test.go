package storagejob_test

import (
	"sort"
	"testing"

	"pgregory.net/rapid"
)

// modelCoverage counts, across one rapid.Check run, which actions of a model-based test ran and
// which model states (and outcomes) were reached ("test your generators", Hughes section 4). A
// model test that never reaches the interesting states passes without testing anything. A nil
// *modelCoverage counts nothing, so the plain property and its coverage twin share one harness.
type modelCoverage struct {
	declared map[string]bool
	actions  map[string]int
	states   map[string]int
}

func newModelCoverage() *modelCoverage {
	return &modelCoverage{declared: map[string]bool{}, actions: map[string]int{}, states: map[string]int{}}
}

// repeat runs t.Repeat over actions with check as the invariant action ("") and records, after
// every step, the action that ran and the states the model is in.
func (c *modelCoverage) repeat(t *rapid.T, actions map[string]func(*rapid.T), check func(*rapid.T), state func() []string) {
	wrapped := make(map[string]func(*rapid.T), len(actions)+1)
	for name, act := range actions {
		c.declare(name)
		wrapped[name] = func(t *rapid.T) {
			act(t)
			c.ran(name)
		}
	}
	wrapped[""] = func(t *rapid.T) {
		check(t)
		c.reached(state()...)
	}
	t.Repeat(wrapped)
}

// declare names actions that must run at least once.
func (c *modelCoverage) declare(names ...string) {
	if c == nil {
		return
	}
	for _, n := range names {
		c.declared[n] = true
	}
}

// ran counts one run of action name.
func (c *modelCoverage) ran(name string) {
	if c != nil {
		c.actions[name]++
	}
}

// reached counts states (or outcomes) the model is in.
func (c *modelCoverage) reached(states ...string) {
	if c == nil {
		return
	}
	for _, s := range states {
		c.states[s]++
	}
}

// require fails unless every declared action ran and every state in states was reached.
func (c *modelCoverage) require(t *testing.T, states ...string) {
	t.Helper()
	var missing []string
	for name := range c.declared {
		if c.actions[name] == 0 {
			missing = append(missing, "action "+name)
		}
	}
	for _, s := range states {
		if c.states[s] == 0 {
			missing = append(missing, "state "+s)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("generator never reached %v (actions %v, states %v)", missing, c.actions, c.states)
	}
}
