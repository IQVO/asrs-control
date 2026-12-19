package usecases_test

import (
	"errors"
	"fmt"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/application/usecases"
	sj "github.com/IQVO/asrs-control/internal/domain/storagejob"
)

// expectErr checks a call's error against the model's prediction (nil = accepted).
func (o *appModel) expectErr(t *rapid.T, name string, err, want error) {
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s: got %v, want %v", name, err, want)
	case want == nil && err != nil:
		t.Fatalf("%s: %v", name, err)
	case want != nil:
		o.cov.reached(name + ":" + want.Error())
	}
}

// returned compares the job a request or a cancel returned with the model's job.
func (o *appModel) returned(t *rapid.T, name string, got *sj.Job, j *amJob) {
	if got == nil || got.ID() != j.id || got.Status() != j.status || got.TelegramID() != j.tg || got.CancelTelegramID() != j.cancelTg {
		t.Fatalf("%s returned %+v, model %+v", name, got, *j)
	}
}

func (o *appModel) predictStore(c, port string) error {
	switch {
	case c == "":
		return usecases.ErrInvalidRequest
	case port == "OUT1":
		return usecases.ErrWrongPortKind
	case port != "IN1":
		return usecases.ErrUnknownPort
	case o.stored[c]:
		return usecases.ErrContainerAlreadyStored
	case o.hasOpen(c):
		return usecases.ErrContainerBusy
	case o.held:
		return usecases.ErrAisleUnavailable
	case o.port == c: // still presented on the output port, its pickup not confirmed
		return usecases.ErrContainerBusy
	case o.free() == 0:
		return usecases.ErrStorageFull
	}
	return nil
}

func (o *appModel) requestStore(t *rapid.T) {
	o.doRequestStore(t, rapid.SampledFrom(append([]string{""}, o.pool...)).Draw(t, "container"),
		rapid.SampledFrom([]string{"IN1", "IN1", "IN1", "OUT1", "IN9"}).Draw(t, "port"))
}

func (o *appModel) doRequestStore(t *rapid.T, c, port string) {
	o.begin()
	got, err := o.svc.RequestStore(o.ctx, usecases.StoreRequest{AsrsID: "ASRS1", ContainerID: c, PortID: port})
	want := o.predictStore(c, port)
	o.expectErr(t, "requestStore", err, want)
	var j *amJob
	if want == nil {
		o.fresh(t, "job id", got.ID())
		j = &amJob{id: got.ID(), container: c, port: "IN1", kind: sj.Store, status: sj.Queued}
		o.order, o.byID[j.id], o.commit = append(o.order, j), j, true
	}
	o.finish(t, "requestStore")
	if j != nil {
		o.returned(t, "requestStore", got, j)
	}
}

func (o *appModel) predictRetrieve(c, port string) error {
	switch {
	case c == "":
		return usecases.ErrInvalidRequest
	case !o.stored[c]:
		return usecases.ErrUnknownContainer
	case port == "IN1":
		return usecases.ErrWrongPortKind
	case port != "" && port != "OUT1":
		return usecases.ErrUnknownPort
	case o.held:
		return usecases.ErrAisleUnavailable
	case o.hasOpen(c):
		return usecases.ErrContainerBusy
	}
	return nil
}

func (o *appModel) requestRetrieve(t *rapid.T) {
	o.doRequestRetrieve(t, rapid.SampledFrom(append([]string{""}, o.pool...)).Draw(t, "container"),
		rapid.SampledFrom([]string{"", "", "OUT1", "IN1", "OUT9"}).Draw(t, "port"))
}

func (o *appModel) doRequestRetrieve(t *rapid.T, c, port string) {
	o.begin()
	got, err := o.svc.RequestRetrieve(o.ctx, usecases.RetrieveRequest{AsrsID: "ASRS1", ContainerID: c, PortID: port})
	want := o.predictRetrieve(c, port)
	o.expectErr(t, "requestRetrieve", err, want)
	var j *amJob
	if want == nil { // an empty port is the aisle's first output port
		o.fresh(t, "job id", got.ID())
		j = &amJob{id: got.ID(), container: c, port: "OUT1", kind: sj.Retrieve, status: sj.Queued}
		o.order, o.byID[j.id], o.commit = append(o.order, j), j, true
	}
	o.finish(t, "requestRetrieve")
	if j != nil {
		o.returned(t, "requestRetrieve", got, j)
	}
}

func (o *appModel) cancel(t *rapid.T) {
	o.doCancel(t, rapid.SampledFrom(o.jobIDs()).Draw(t, "job"))
}

func (o *appModel) doCancel(t *rapid.T, id string) {
	o.begin()
	got, err := o.svc.Cancel(o.ctx, "ASRS1", id)
	j := o.byID[id]
	var want error
	switch {
	case j == nil:
		want = usecases.ErrJobNotFound
	case j.status == sj.Queued: // cancelled at once
		o.failed(j, sj.Cancelled, sj.ReasonCancelled, "")
	case j.status == sj.Dispatched || j.status == sj.Acknowledged: // asks the PLC with a CANCEL
		j.status = sj.CancelRequested
		o.wantCmds = append(o.wantCmds, amCmd{telegrams.CmdCancel, j})
	case j.status == sj.CancelRequested: // a repeated cancel keeps the first CANCEL
		o.cov.reached("cancel:repeated")
	case j.status == sj.AwaitingArrival:
		want = sj.ErrNotCancellable
	default:
		want = sj.ErrJobEnded
	}
	o.expectErr(t, "cancel", err, want)
	o.commit = want == nil
	o.finish(t, "cancel")
	if want == nil {
		o.returned(t, "cancel", got, j)
	}
}

// pickTelegram is a command or CANCEL telegram id the PLC could answer, or an unknown one.
func (o *appModel) pickTelegram(t *rapid.T) string {
	ids := []string{"tg-nope"}
	for _, j := range o.order {
		if j.tg != "" {
			ids = append(ids, j.tg)
		}
		if j.cancelTg != "" {
			ids = append(ids, j.cancelTg)
		}
	}
	return rapid.SampledFrom(ids).Draw(t, "telegram")
}

func (o *appModel) byTelegram(tg string) *amJob {
	for _, j := range o.order {
		if tg != "" && (j.tg == tg || j.cancelTg == tg) {
			return j
		}
	}
	return nil
}

func (o *appModel) revert(j *amJob) {
	j.status, j.cancelTg = sj.Dispatched, ""
	if j.acked {
		j.status = sj.Acknowledged
	}
	o.cov.reached("cancel:reverted:" + string(j.status))
}

func (o *appModel) ack(t *rapid.T) {
	o.doAck(t, o.pickTelegram(t), rapid.IntRange(0, 3).Draw(t, "refused") > 0, "NO_CAPACITY")
}

func (o *appModel) doAck(t *rapid.T, tg string, accepted bool, reason string) {
	o.begin()
	err := o.svc.HandleAck(o.ctx, "ASRS1", tg, accepted, reason)
	o.expectErr(t, "ack", err, nil)
	j := o.byTelegram(tg)
	o.commit = j != nil
	switch {
	case j == nil:
	case tg == j.cancelTg:
		if j.open() && j.status == sj.CancelRequested {
			if accepted {
				o.failed(j, sj.Cancelled, sj.ReasonCancelled, "")
			} else {
				o.revert(j)
			}
		}
	case !j.open() || !j.inFlight() || (accepted && j.acked): // a late or repeated ACK
	case !accepted:
		o.failed(j, sj.Failed, sj.ReasonCommandRefused, reason)
	default:
		if j.status == sj.Dispatched {
			j.status = sj.Acknowledged
		}
		j.acked = true
	}
	o.finish(t, "ack")
}

func (o *appModel) expire(t *rapid.T) {
	o.begin()
	tg := o.pickTelegram(t)
	err := o.svc.HandleExpired(o.ctx, "ASRS1", tg)
	o.expectErr(t, "expire", err, nil)
	j := o.byTelegram(tg)
	o.commit = j != nil
	switch {
	case j == nil || !j.open():
	case tg == j.cancelTg:
		if j.status == sj.CancelRequested {
			o.revert(j)
		}
	case !j.acked && j.inFlight(): // a command nobody answered
		o.failed(j, sj.Failed, sj.ReasonEquipmentUnreachable, "")
	}
	o.finish(t, "expire")
}

// up delivers one PLC up telegram with a fresh telegram id: it is answered with a fresh ACK id,
// and apply predicts its effect.
func (o *appModel) up(t *rapid.T, u telegrams.UpTelegram, apply func()) {
	o.begin()
	o.nUp++
	u.TelegramID = fmt.Sprintf("up-%d", o.nUp)
	u.Timestamp = o.clock.Now().Add(-time.Duration(rapid.IntRange(0, 900).Draw(t, "plcLag")) * time.Millisecond)
	ack, err := o.svc.HandleUp(o.ctx, "ASRS1", u)
	o.expectErr(t, "up "+u.Type, err, nil)
	o.fresh(t, "ACK id", ack)
	o.acks[u.TelegramID] = ack
	o.ups = append(o.ups, u)
	apply()
	o.finish(t, "up "+u.Type)
}

var amPLCReasons = map[string]sj.Reason{"E_MOTOR": sj.ReasonEquipmentFault, "CONTAINER_NOT_AT_PORT": sj.ReasonContainerNotAtPort,
	"PORT_OCCUPIED": sj.ReasonPortOccupied}

func (o *appModel) jobDone(t *rapid.T) { o.doJobDone(t, rapid.SampledFrom(o.jobIDs()).Draw(t, "job")) }

func (o *appModel) doJobDone(t *rapid.T, id string) {
	o.up(t, telegrams.UpTelegram{Type: telegrams.UpJobDone, JobID: id}, func() {
		j := o.byID[id]
		o.commit = j != nil // an unknown job is acknowledged and ignored
		if j == nil || !j.open() || !j.inFlight() {
			return // a duplicate, late or stray JOB_DONE
		}
		if o.unit == j.id {
			o.unit = ""
		}
		if j.kind == sj.Store {
			o.stored[j.container] = true
			o.end(j, sj.Done, "", "")
			o.jobEvent("ContainerStored", j, map[string]any{"container_id": j.container, "port_id": j.port})
			return
		}
		delete(o.stored, j.container)
		o.port, j.status = j.container, sj.AwaitingArrival
	})
}

func (o *appModel) jobFailed(t *rapid.T) {
	id := rapid.SampledFrom(o.jobIDs()).Draw(t, "job")
	code := rapid.SampledFrom([]string{"E_MOTOR", "CONTAINER_NOT_AT_PORT", "PORT_OCCUPIED"}).Draw(t, "code")
	o.doJobFailed(t, id, code)
}

func (o *appModel) doJobFailed(t *rapid.T, id, code string) {
	o.up(t, telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: id, Reason: code}, func() {
		j := o.byID[id]
		o.commit = j != nil
		if j != nil && j.open() && j.inFlight() {
			o.failed(j, sj.Failed, amPLCReasons[code], code)
		}
	})
}

func (o *appModel) unitState(t *rapid.T) {
	unit := rapid.SampledFrom([]string{"A1", "A1", "A1", "A1", "A9"}).Draw(t, "unit")
	o.doUnitState(t, unit, rapid.SampledFrom([]string{"IDLE", "EXECUTE", "EXECUTE", "HELD", "STOPPED"}).Draw(t, "state"))
}

func (o *appModel) doUnitState(t *rapid.T, unit, state string) {
	o.up(t, telegrams.UpTelegram{Type: telegrams.UpUnitState, UnitID: unit, State: state}, func() {
		o.commit = unit == "A1"
		if unit != "A1" || state == o.state || (state != "IDLE" && state != "EXECUTE" && state != "HELD") {
			return // another aisle's unit, no change, or a state protocol v1 does not send
		}
		o.wantEvs = append(o.wantEvs, amEvent{typ: "com.warehouse.wes.asrs-control.equipmentunit.EquipmentStateChanged",
			subject: "ASRS1/A1", data: map[string]any{"state": state, "previous_state": o.state}})
		o.state, o.held = state, state == "HELD"
		if !o.held {
			return
		}
		for _, j := range o.order { // D8: a held unit fails every queued job, in acceptance order
			if j.status == sj.Queued {
				o.failed(j, sj.Failed, sj.ReasonEquipmentFault, "")
			}
		}
	})
}

func (o *appModel) portArrival(t *rapid.T) {
	port := rapid.SampledFrom([]string{"OUT1", "OUT1", "OUT1", "IN1", "OUT9"}).Draw(t, "port")
	scanned := o.port
	if aw := o.awaitingOn("OUT1"); aw != nil {
		scanned = aw.container
	}
	o.doPortArrival(t, port, rapid.SampledFrom([]string{scanned, scanned, "", "C9"}).Draw(t, "scanned"))
}

func (o *appModel) doPortArrival(t *rapid.T, port, scanned string) {
	o.up(t, telegrams.UpTelegram{Type: telegrams.UpPortArrival, PortID: port, ContainerID: scanned}, func() {
		o.commit = port == "OUT1" // an input port or an unknown one is acknowledged and ignored
		j := o.awaitingOn(port)
		if !o.commit || j == nil {
			return
		}
		o.end(j, sj.Done, "", "")
		scan := "MISMATCH"
		switch scanned {
		case "":
			scan = "NO_READ"
		case j.container:
			scan = "READ"
		}
		o.cov.reached("scan:" + scan)
		o.jobEvent("ContainerPresentedAtPort", j, map[string]any{"scan_result": scan, "container_id": j.container})
	})
}

// replay sends an up telegram again under its telegram id: the PLC retransmitted it. It gets the
// first ACK and changes nothing, publishes nothing, sends nothing.
func (o *appModel) replay(t *rapid.T) {
	if len(o.ups) == 0 {
		return
	}
	u := rapid.SampledFrom(o.ups).Draw(t, "telegram")
	if rapid.Bool().Draw(t, "otherContent") { // the id alone decides
		u.JobID, u.State, u.ContainerID = "sj-nope", "HELD", "C9"
	}
	o.begin()
	ack, err := o.svc.HandleUp(o.ctx, "ASRS1", u)
	o.expectErr(t, "replay", err, nil)
	if ack != o.acks[u.TelegramID] {
		t.Fatalf("replay of %s got ACK %q, the first delivery got %q", u.TelegramID, ack, o.acks[u.TelegramID])
	}
	o.cov.reached("replay")
	o.finish(t, "replay")
}

func (o *appModel) pickup(t *rapid.T) {
	port := rapid.SampledFrom([]string{"OUT1", "OUT1", "OUT1", "IN1", "OUT9"}).Draw(t, "port")
	o.doPickup(t, port, rapid.SampledFrom([]string{o.port, o.port, "", "C9"}).Draw(t, "container"))
}

func (o *appModel) doPickup(t *rapid.T, port, c string) {
	o.begin()
	err := o.svc.ConfirmPickup(o.ctx, "ASRS1", port, c)
	var want error
	switch {
	case port == "IN1":
		want = usecases.ErrWrongPortKind
	case port != "OUT1":
		want = usecases.ErrUnknownPort
	case c == "":
		want = usecases.ErrInvalidRequest
	case c != o.port:
		want = usecases.ErrPortNotPresenting
	}
	o.expectErr(t, "pickup", err, want)
	if want == nil {
		o.port, o.commit = "", true
	}
	o.finish(t, "pickup")
}
