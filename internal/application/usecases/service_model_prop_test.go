package usecases_test

import (
	"sort"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/application/usecases"
	sj "github.com/IQVO/asrs-control/internal/domain/storagejob"
)

// freshContainer is a pool container a store can take: not in the rack, no open job, not on the port.
func (o *appModel) freshContainer() string {
	for _, c := range o.pool {
		if !o.stored[c] && !o.hasOpen(c) && o.port != c {
			return c
		}
	}
	return ""
}

// happy lists the next commands of the store, retrieve, cancel and pickup paths, including the
// refusals those paths meet (a store while held or full, a second retrieve, a late cancel).
func (o *appModel) happy(t *rapid.T) []func() {
	next := o.happyRack(t)
	next = append(next, o.happyUnit(t)...)
	next = append(next, o.happyPort(t)...)
	if o.held {
		next = append(next, func() { o.doUnitState(t, "A1", "IDLE") })
	} else if len(o.order) > 0 {
		next = append(next, func() { o.doUnitState(t, "A1", "HELD") })
	}
	return next
}

func (o *appModel) happyRack(t *rapid.T) []func() {
	var next []func()
	if c := o.freshContainer(); c != "" {
		next = append(next, func() { o.doRequestStore(t, c, "IN1") }, func() { o.doRequestStore(t, c, "IN1") })
	}
	var stored []string
	for _, c := range o.pool {
		if o.stored[c] {
			stored = append(stored, c)
		}
	}
	if len(stored) > 0 {
		c := rapid.SampledFrom(stored).Draw(t, "retrieve")
		next = append(next, func() { o.doRequestRetrieve(t, c, "") }, func() { o.doRequestRetrieve(t, c, "") })
	}
	for _, j := range o.order {
		if j.status == sj.Queued {
			next = append(next, func() { o.doCancel(t, j.id) })
			break
		}
	}
	return next
}

func (o *appModel) happyUnit(t *rapid.T) []func() {
	j := o.byID[o.unit]
	if j == nil {
		return nil
	}
	code := rapid.SampledFrom([]string{"E_MOTOR", "CONTAINER_NOT_AT_PORT", "PORT_OCCUPIED"}).Draw(t, "code")
	failed := func() { o.doJobFailed(t, j.id, code) }
	next := []func(){func() { o.doJobDone(t, j.id) }, func() { o.doJobDone(t, j.id) }, failed, failed, func() { o.doCancel(t, j.id) }}
	if !j.acked {
		next = append(next, func() { o.doAck(t, j.tg, true, "") })
	}
	if j.status == sj.CancelRequested {
		refused := func() { o.doAck(t, j.cancelTg, false, "") }
		next = append(next, func() { o.doAck(t, j.cancelTg, true, "") }, refused, refused)
	}
	return next
}

func (o *appModel) happyPort(t *rapid.T) []func() {
	if aw := o.awaitingOn("OUT1"); aw != nil {
		scanned := rapid.SampledFrom([]string{aw.container, "", "C9"}).Draw(t, "scanned")
		return []func(){func() { o.doPortArrival(t, "OUT1", scanned) }, func() { o.doPortArrival(t, "OUT1", scanned) },
			func() { o.doCancel(t, aw.id) }, func() { o.doPickup(t, "OUT1", o.port) }} // a pickup before the arrival
	}
	if o.port != "" {
		return []func(){func() { o.doPickup(t, "OUT1", o.port) }}
	}
	return nil
}

// advance runs one next command of the paths above through the same checked methods, so the
// loop reaches a full rack, a retrieve waiting for its port and a pending cancel at 100 checks.
func (o *appModel) advance(t *rapid.T) {
	if next := o.happy(t); len(next) > 0 {
		next[rapid.IntRange(0, len(next)-1).Draw(t, "next")]()
	}
}

func (o *appModel) actions() (map[string]func(*rapid.T), []string) {
	acts := map[string]func(*rapid.T){
		"requestStore": o.requestStore, "requestRetrieve": o.requestRetrieve, "cancel": o.cancel, "ack": o.ack,
		"expire": o.expire, "jobDone": o.jobDone, "jobFailed": o.jobFailed, "unitState": o.unitState,
		"portArrival": o.portArrival, "replay": o.replay, "pickup": o.pickup, "advance": o.advance,
	}
	menu := make([]string, 0, len(acts)+8)
	for name := range acts {
		menu = append(menu, name)
	}
	sort.Strings(menu)
	for range 8 {
		menu = append(menu, "advance")
	}
	return acts, menu
}

func runServiceModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		o := newAppModel(t, cov)
		acts, menu := o.actions()
		for name := range acts {
			cov.declare(name)
		}
		o.check(t)
		// An explicit loop, not t.Repeat: a uniform draw over 12 commands rarely fills the rack or
		// gets a retrieve to wait for its port in rapid's ~30 steps (PBT.md "Model-based coverage").
		for range rapid.IntRange(5, 80).Draw(t, "steps") {
			name := rapid.SampledFrom(menu).Draw(t, "action")
			acts[name](t)
			cov.ran(name)
			o.check(t)
			cov.reached(o.labels()...)
		}
	})
}

// TestServiceModelProp drives the Service over the in-memory adapters with random REST commands
// (store, retrieve, cancel, pickup), PLC answers (ACK / refused ACK / expiry of a command or a
// CANCEL) and PLC up telegrams (JOB_DONE, JOB_FAILED, UNIT_STATE, PORT_ARRIVAL), legal and
// illegal, and checks every call against the model: the documented refusal or the accepted job
// (a fresh id, its status after the scheduling pass), the exact commands sent to the PLC (one job
// at a time, in acceptance order, a retrieve waiting while its port is in use, nothing for a held
// unit), every published CloudEvent (type, subject, count and the checked data: reason, scan
// result, capacity), and afterwards every job, the storage map and the unit. A PLC telegram
// retransmitted under its id gets its first ACK and changes, publishes and sends nothing.
func TestServiceModelProp(t *testing.T) { runServiceModel(t, nil) }

// TestServiceModelPropCoverage: over three runs at rapid's default 100 checks the generator runs
// every command and reaches every job outcome, a full rack, a held unit, a retrieve waiting for its
// port, a pending and a reverted cancel, a replayed telegram, every event type and the main
// refusals. (One run of 100 misses one of these ~40 outcomes in about 7% of runs; three never did
// in 500 repetitions.)
func TestServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		runServiceModel(t, cov)
	}
	cov.require(t, "STORE/DONE", "RETRIEVE/AWAITING_ARRIVAL", "RETRIEVE/DONE", "STORE/CANCEL_REQUESTED", "RETRIEVE/CANCEL_REQUESTED",
		"STORE/CANCELLED/CANCELLED", "RETRIEVE/CANCELLED/CANCELLED", "STORE/FAILED/EQUIPMENT_FAULT", "RETRIEVE/FAILED/EQUIPMENT_FAULT",
		"STORE/FAILED/COMMAND_REFUSED", "STORE/FAILED/EQUIPMENT_UNREACHABLE", "RETRIEVE/FAILED/PORT_OCCUPIED",
		"unit:HELD", "unit:EXECUTE", "full", "portHeld", "scheduler:retrieveWaitsForItsPort", "cancel:repeated",
		"cancel:reverted:ACKNOWLEDGED", "cancel:reverted:DISPATCHED", "replay", "scan:READ", "scan:NO_READ", "scan:MISMATCH",
		"event:storagejob.ContainerStored", "event:storagejob.ContainerPresentedAtPort", "event:storagejob.StorageJobFailed",
		"event:equipmentunit.EquipmentStateChanged", "event:asrs.AsrsCapacityChanged",
		"requestStore:"+usecases.ErrStorageFull.Error(), "requestStore:"+usecases.ErrAisleUnavailable.Error(), "requestStore:"+usecases.ErrContainerBusy.Error(),
		"requestStore:"+usecases.ErrContainerAlreadyStored.Error(), "requestRetrieve:"+usecases.ErrUnknownContainer.Error(), "requestRetrieve:"+usecases.ErrContainerBusy.Error(),
		"cancel:"+sj.ErrNotCancellable.Error(), "cancel:"+sj.ErrJobEnded.Error(), "pickup:"+usecases.ErrPortNotPresenting.Error())
}
