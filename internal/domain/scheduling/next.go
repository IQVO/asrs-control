// Package scheduling decides what one aisle's unit does next (ADR 0002). It is a pure
// function of the aisle's StorageMap, its EquipmentUnit and its open jobs.
package scheduling

import (
	"github.com/IQVO/asrs-control/internal/domain/equipment"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

type Action string

const (
	None      Action = ""
	Dispatch  Action = "DISPATCH"
	Reshuffle Action = "RESHUFFLE"
	Fail      Action = "FAIL"
)

// Decision is the scheduler's answer. Blocked is set for Reshuffle, Reason for Fail. Waiting is
// every output port whose next queued retrieve is unreachable behind a blocked front, with the
// block it waits on (ADR 0007); it is computed on every pass, whatever the action.
type Decision struct {
	Action  Action
	Job     *storagejob.Job
	Blocked layout.Position
	Reason  storagejob.Reason
	Waiting []Wait
}

// Wait is an output port stalled in order (invariant 4) behind a PositionBlock.
type Wait struct{ PortID, BlockID string }

// Next picks the aisle's next action. open holds the aisle's open jobs in acceptance order.
func Next(m *storagemap.Map, u *equipment.Unit, open []*storagejob.Job) Decision {
	waiting := Waiting(m, open)
	if u.Busy() || !u.Available() {
		return Decision{Waiting: waiting}
	}
	for _, j := range open {
		if j.Status() == storagejob.Queued && j.Kind() == storagejob.Reshuffle {
			return Decision{Action: Dispatch, Job: j, Waiting: waiting}
		}
	}
	held := heldPorts(open)
	for _, j := range open {
		if j.Status() != storagejob.Queued {
			continue
		}
		if d, ok := consider(m, j, held); ok {
			d.Waiting = waiting
			return d
		}
	}
	return Decision{Waiting: waiting}
}

// Waiting lists, per output port in acceptance order, the block the port's first waiting
// retrieve is unreachable behind. A port held by a retrieve AWAITING_ARRIVAL is not waiting on a
// block.
func Waiting(m *storagemap.Map, open []*storagejob.Job) []Wait {
	var out []Wait
	seen := heldPorts(open)
	for _, j := range open {
		if j.Status() != storagejob.Queued || j.Kind() != storagejob.Retrieve || seen[j.PortID()] {
			continue
		}
		seen[j.PortID()] = true // only the port's first queued retrieve decides
		if b, ok := waitsOn(m, j); ok {
			out = append(out, Wait{PortID: j.PortID(), BlockID: b.ID})
		}
	}
	return out
}

// waitsOn is the block a queued retrieve is unreachable behind: its container's own position is
// not in doubt, but the front it is reached through is blocked.
func waitsOn(m *storagemap.Map, j *storagejob.Job) (storagemap.Block, bool) {
	pos, ok := m.Position(j.ContainerID())
	if !ok || m.Blocked(pos) || !m.Unreachable(pos) {
		return storagemap.Block{}, false
	}
	return m.BlockAt(pos.Front())
}

// heldPorts are the output ports a retrieve AWAITING_ARRIVAL still holds (invariant 4).
func heldPorts(open []*storagejob.Job) map[string]bool {
	held := map[string]bool{}
	for _, j := range open {
		if j.Status() == storagejob.AwaitingArrival {
			held[j.PortID()] = true
		}
	}
	return held
}

func consider(m *storagemap.Map, j *storagejob.Job, held map[string]bool) (Decision, bool) {
	if j.Kind() != storagejob.Retrieve {
		return Decision{Action: Dispatch, Job: j}, true
	}
	port := j.PortID()
	if held[port] || !m.PortFree(port) { // a later retrieve to this port sees the same answer
		return Decision{}, false
	}
	pos, ok := m.Position(j.ContainerID())
	if !ok || m.Blocked(pos) { // the container's own position is in doubt (ADR 0007)
		return Decision{Action: Fail, Job: j, Reason: storagejob.ReasonStorageMapMismatch}, true
	}
	if _, waits := waitsOn(m, j); waits { // behind a blocked front: wait for the release, hold the port (invariant 4)
		held[port] = true
		return Decision{}, false
	}
	if _, blocked := m.Blocker(pos); blocked {
		return Decision{Action: Reshuffle, Job: j, Blocked: pos}, true
	}
	return Decision{Action: Dispatch, Job: j}, true
}
