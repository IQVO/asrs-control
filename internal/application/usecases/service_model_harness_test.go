package usecases_test

import (
	"context"
	"io"
	"log/slog"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/events"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/memory"
	"github.com/IQVO/asrs-control/internal/application/outbox"
	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/application/usecases"
	"github.com/IQVO/asrs-control/internal/domain/capacity"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	sj "github.com/IQVO/asrs-control/internal/domain/storagejob"
)

// amLayout is one aisle, one level, three single-deep slots: no reshuffle and no PositionBlock
// can arise, so the model needs neither (the domain models cover both).
func amLayout() layout.Layout {
	return layout.Layout{ID: "ASRS1", Aisles: 1, Levels: 1, Slots: 3, Cost: layout.Cost{PerLevel: 1, PerSlot: 1},
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput}}}
}

const amPositions = 3

// amJob is the model of one external job.
type amJob struct {
	id, container, port string
	kind                sj.Kind
	status              sj.Status
	tg, cancelTg        string
	acked               bool
	reason              sj.Reason
	plcReason           string
}

func (j *amJob) open() bool {
	return j.status != sj.Done && j.status != sj.Failed && j.status != sj.Cancelled
}

func (j *amJob) inFlight() bool {
	return j.status == sj.Dispatched || j.status == sj.Acknowledged || j.status == sj.CancelRequested
}

// amEvent is one CloudEvent the model predicts: its type, its subject and the data fields it checks.
type amEvent struct {
	typ, subject string
	data         map[string]any
}

type amCmd struct {
	typ telegrams.CommandType
	job *amJob
}

// appModel is the oracle of the Service over the in-memory adapters: which containers are in the
// rack and on the output port, every external job's status and telegrams, the unit's state and its
// one job, the last published capacity, and the ACK each PLC telegram id got. The scheduler is
// restated from ADR 0002 for this layout: one job at a time, in acceptance order, a retrieve waits
// while its output port holds a container or another retrieve awaits its arrival there, and a held
// unit takes nothing.
type appModel struct {
	cov    *modelCoverage
	ctx    context.Context
	svc    *usecases.Service
	l      layout.Layout
	clock  *memory.Clock
	evs    *memory.Events
	repo   *memory.StorageJobs
	maps   *memory.StorageMaps
	units  *memory.Units
	down   *memory.Downlink
	pool   []string
	stored map[string]bool
	port   string
	order  []*amJob
	byID   map[string]*amJob
	held   bool
	unit   string // the job the unit runs
	state  string // the unit's PackML state as last reported
	capOK  bool
	capPub capacity.Snapshot
	acks   map[string]string // up telegram id -> its ACK id
	ups    []telegrams.UpTelegram
	ids    map[string]bool // every id the service handed out
	// expectations of the current call
	commit                 bool
	wantEvs                []amEvent
	wantCmds               []amCmd
	seenEvs, seenCmds, nUp int
}

func newAppModel(t *rapid.T, cov *modelCoverage) *appModel {
	st := memory.NewStore()
	o := &appModel{cov: cov, ctx: context.Background(), l: amLayout(), clock: memory.NewClock(t0), evs: memory.NewEvents(st),
		repo: memory.NewStorageJobs(st), maps: memory.NewStorageMaps(st), units: memory.NewUnits(st), down: memory.NewDownlink(),
		pool: []string{"C0", "C1", "C2", "C3"}, stored: map[string]bool{}, byID: map[string]*amJob{}, state: "IDLE",
		acks: map[string]string{}, ids: map[string]bool{}}
	svc, err := usecases.New(usecases.Deps{Layouts: []layout.Layout{o.l}, UoW: memory.NewUnitOfWork(st), Maps: o.maps,
		Jobs: o.repo, Units: o.units, Capacity: memory.NewCapacities(st), Telegrams: memory.NewTelegrams(st), Events: o.evs,
		Downlink: o.down, Clock: o.clock, IDs: memory.NewIDs("id-"), Velocity: usecases.VelocityPolicy{Window: 24 * time.Hour, FastRetrievals: 2},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Prepare(o.ctx); err != nil {
		t.Fatal(err)
	}
	o.svc = svc
	return o
}

// fresh records an id the service minted and fails if it was handed out before.
func (o *appModel) fresh(t *rapid.T, what, id string) {
	if id == "" || o.ids[id] {
		t.Fatalf("%s %q is empty or was handed out before", what, id)
	}
	o.ids[id] = true
}

// begin starts one call: a second passes and no expectation is pending.
func (o *appModel) begin() {
	o.clock.Advance(time.Second)
	o.commit, o.wantEvs, o.wantCmds = false, nil, nil
}

func (o *appModel) jobEvent(name string, j *amJob, data map[string]any) {
	o.wantEvs = append(o.wantEvs, amEvent{typ: "com.warehouse.wes.asrs-control.storagejob." + name, subject: j.id, data: data})
}

func (o *appModel) openStores() int {
	n := 0
	for _, j := range o.order {
		if j.kind == sj.Store && j.open() {
			n++
		}
	}
	return n
}

func (o *appModel) free() int { return amPositions - len(o.stored) - o.openStores() }

func (o *appModel) openJobs() int {
	n := 0
	for _, j := range o.order {
		if j.open() {
			n++
		}
	}
	return n
}

func (o *appModel) hasOpen(c string) bool {
	for _, j := range o.order {
		if j.container == c && j.open() {
			return true
		}
	}
	return false
}

func (o *appModel) awaitingOn(port string) *amJob {
	for _, j := range o.order {
		if j.port == port && j.status == sj.AwaitingArrival {
			return j
		}
	}
	return nil
}

// end ends j and frees what it held: its reservation and the unit.
func (o *appModel) end(j *amJob, s sj.Status, r sj.Reason, plcReason string) {
	j.status, j.reason, j.plcReason = s, r, plcReason
	if o.unit == j.id {
		o.unit = ""
	}
}

// failed ends j with r and predicts its StorageJobFailed.
func (o *appModel) failed(j *amJob, s sj.Status, r sj.Reason, plcReason string) {
	o.end(j, s, r, plcReason)
	o.jobEvent("StorageJobFailed", j, map[string]any{"reason": string(r), "job_kind": string(j.kind), "plc_reason": plcReason})
	o.cov.reached(string(j.kind) + "/" + string(s) + "/" + string(r))
}

// settle is the scheduling pass that ends every committed aisle unit of work.
func (o *appModel) settle() {
	if o.unit != "" || o.held {
		return
	}
	for _, j := range o.order {
		if j.status != sj.Queued {
			continue
		}
		if j.kind == sj.Retrieve && (o.port != "" || o.awaitingOn(j.port) != nil) {
			o.cov.reached("scheduler:retrieveWaitsForItsPort")
			continue
		}
		j.status, o.unit = sj.Dispatched, j.id
		typ := telegrams.CmdStore
		if j.kind == sj.Retrieve {
			typ = telegrams.CmdRetrieve
		}
		o.wantCmds = append(o.wantCmds, amCmd{typ, j})
		return
	}
}

// publishCapacity predicts AsrsCapacityChanged when the snapshot moved (or was never published).
func (o *appModel) publishCapacity() {
	avail := 1
	if o.held {
		avail = 0
	}
	snap := capacity.Snapshot{AsrsID: "ASRS1", UnitsTotal: 1, UnitsAvailable: avail, PositionsTotal: amPositions,
		PositionsFree: o.free(), OpenJobs: o.openJobs()}
	if o.capOK && snap == o.capPub {
		return
	}
	o.capOK, o.capPub = true, snap
	o.wantEvs = append(o.wantEvs, amEvent{typ: "com.warehouse.wes.asrs-control.asrs.AsrsCapacityChanged", subject: "ASRS1",
		data: map[string]any{"units_available": float64(avail), "positions_free": float64(snap.PositionsFree), "open_jobs": float64(snap.OpenJobs)}})
}

// finish ends one call: a committed aisle unit of work runs the scheduler and refreshes the
// capacity; then the commands sent and the CloudEvents published must be exactly the predicted ones.
func (o *appModel) finish(t *rapid.T, name string) {
	if o.commit {
		o.settle()
		o.publishCapacity()
	}
	o.checkCommands(t, name)
	o.checkCloudEvents(t, name)
}

func (o *appModel) checkCommands(t *rapid.T, name string) {
	sent := o.down.Sent("ASRS1")[o.seenCmds:]
	o.seenCmds += len(sent)
	if len(sent) != len(o.wantCmds) {
		t.Fatalf("%s sent %d commands %+v, model %d", name, len(sent), sent, len(o.wantCmds))
	}
	for i, w := range o.wantCmds {
		c := sent[i]
		if c.Type != w.typ || c.JobID != w.job.id {
			t.Fatalf("%s sent %s for %s, model %s for %s", name, c.Type, c.JobID, w.typ, w.job.id)
		}
		o.fresh(t, "telegram id", c.TelegramID)
		if w.typ == telegrams.CmdCancel {
			w.job.cancelTg = c.TelegramID
			continue
		}
		if c.ContainerID != w.job.container || c.PortID != w.job.port {
			t.Fatalf("%s: command %+v, model container %s port %s", name, c, w.job.container, w.job.port)
		}
		w.job.tg = c.TelegramID
	}
}

type amRecorder struct{ msgs []outbox.Message }

func (r *amRecorder) Insert(_ context.Context, msgs ...outbox.Message) error {
	r.msgs = append(r.msgs, msgs...)
	return nil
}

// checkCloudEvents encodes the call's new domain events with the production sink, decodes every
// outbox row as CloudEvents 1.0 and compares type, subject and the checked data with the model.
func (o *appModel) checkCloudEvents(t *rapid.T, name string) {
	all := o.evs.All()
	evs := all[o.seenEvs:]
	o.seenEvs = len(all)
	rec := &amRecorder{}
	if err := events.NewSink(rec, func() string { return "11111111-2222-4333-8444-555555555555" }).Append(o.ctx, evs...); err != nil {
		t.Fatalf("%s: encode %v: %v", name, evs, err)
	}
	if len(rec.msgs) != 2*len(o.wantEvs) {
		t.Fatalf("%s published %d rows for %#v, model %d events %+v", name, len(rec.msgs), evs, len(o.wantEvs), o.wantEvs)
	}
	for i, m := range rec.msgs {
		w := o.wantEvs[i/2]
		e, err := cloudevents.Decode(m.Value)
		if err != nil {
			t.Fatalf("%s: row %d is not a CloudEvent: %v", name, i, err)
		}
		if e.Type() != w.typ || e.Subject() != w.subject {
			t.Fatalf("%s: event %d is %s/%s, model %s/%s", name, i/2, e.Type(), e.Subject(), w.typ, w.subject)
		}
		var data map[string]any
		if err := e.DataAs(&data); err != nil {
			t.Fatalf("%s: event data: %v", name, err)
		}
		for k, v := range w.data {
			if got := data[k]; got != v && (v != "" || got != nil) {
				t.Fatalf("%s: %s %s = %v, model %v (data %v)", name, w.typ, k, got, v, data)
			}
		}
	}
	for _, w := range o.wantEvs {
		o.cov.reached("event:" + w.typ[len("com.warehouse.wes.asrs-control."):])
	}
}

// check compares every job, the storage map and the unit with the model.
func (o *appModel) check(t *rapid.T) {
	for _, j := range o.order {
		got, err := o.repo.Get(o.ctx, j.id)
		if err != nil {
			t.Fatalf("job %s: %v", j.id, err)
		}
		g := amJob{id: got.ID(), container: got.ContainerID(), port: got.PortID(), kind: got.Kind(), status: got.Status(),
			tg: got.TelegramID(), cancelTg: got.CancelTelegramID(), acked: got.Acked(), reason: got.Reason(), plcReason: got.PLCReason()}
		if g != *j {
			t.Fatalf("job\n got %+v\nwant %+v", g, *j)
		}
	}
	m, err := o.maps.Get(o.ctx, o.l, 1)
	if err != nil {
		t.Fatalf("storage map: %v", err)
	}
	if m.Occupied() != len(o.stored) || m.Free() != o.free() || m.Presented("OUT1") != o.port {
		t.Fatalf("map occupied/free/port = %d/%d/%q, model %d/%d/%q", m.Occupied(), m.Free(), m.Presented("OUT1"), len(o.stored), o.free(), o.port)
	}
	for _, c := range o.pool {
		if _, in := m.Position(c); in != o.stored[c] {
			t.Fatalf("container %s in the rack = %v, model %v", c, in, o.stored[c])
		}
	}
	us, err := o.units.List(o.ctx, "ASRS1")
	if err != nil || len(us) != 1 {
		t.Fatalf("units: %v %v", us, err)
	}
	if string(us[0].State()) != o.state || us[0].CurrentJob() != o.unit {
		t.Fatalf("unit %s job %q, model %s job %q", us[0].State(), us[0].CurrentJob(), o.state, o.unit)
	}
}

func (o *appModel) labels() []string {
	out := []string{"unit:" + o.state}
	for _, j := range o.order {
		out = append(out, string(j.kind)+"/"+string(j.status))
	}
	if o.port != "" {
		out = append(out, "portHeld")
	}
	if o.free() == 0 {
		out = append(out, "full")
	}
	return out
}

func (o *appModel) jobIDs() []string {
	out := []string{"sj-nope"}
	for _, j := range o.order {
		out = append(out, j.id)
	}
	return out
}
