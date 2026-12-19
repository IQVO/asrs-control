package storagejob_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	sj "github.com/IQVO/asrs-control/internal/domain/storagejob"
)

var jobT0 = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func jobPos(level, slot, depth int) layout.Position {
	return layout.Position{Aisle: 2, Level: level, Slot: slot, Depth: depth}
}

// jobModel is the oracle of one StorageJob: the lifecycle table of the asrs-control context page
// (QUEUED -> DISPATCHED -> ACKNOWLEDGED -> DONE / AWAITING_ARRIVAL -> DONE, FAILED, CANCELLED via
// CANCEL_REQUESTED) written out as plain fields, with its own clock. The identity fields are the
// constructor's literal arguments, never read back from the aggregate.
type jobModel struct {
	j         *sj.Job
	cov       *modelCoverage
	kind      sj.Kind
	reference string
	status    sj.Status
	acked     bool
	from, to  layout.Position
	telegram  string
	cancelID  string
	reason    sj.Reason
	plcReason string
	endedAt   time.Time
	seq       int64
	now       time.Time
	tg        int
}

func newJobModel(t *rapid.T, cov *modelCoverage, kind sj.Kind) *jobModel {
	m := &jobModel{cov: cov, kind: kind, reference: rapid.SampledFrom([]string{"", "REF-7"}).Draw(t, "reference"),
		status: sj.Queued, now: jobT0}
	spec := sj.Spec{ID: "sj-1", AsrsID: "ASRS1", Aisle: 2, ContainerID: "C-1", Reference: m.reference, At: jobT0}
	var err error
	switch kind {
	case sj.Store:
		m.to = jobPos(3, 4, 1)
		spec.PortID, spec.To = "IN2", m.to
		m.j, err = sj.NewStore(spec)
	case sj.Retrieve:
		spec.PortID = "OUT2"
		m.j, err = sj.NewRetrieve(spec)
	default:
		m.from, m.to = jobPos(1, 1, 1), jobPos(2, 2, 2)
		spec.ParentID, spec.From, spec.To = "sj-0", m.from, m.to
		m.j, err = sj.NewReshuffle(spec)
	}
	if err != nil {
		t.Fatalf("new %s: %v", kind, err)
	}
	return m
}

func (m *jobModel) port() string {
	switch m.kind {
	case sj.Store:
		return "IN2"
	case sj.Retrieve:
		return "OUT2"
	}
	return ""
}

func (m *jobModel) parent() string {
	if m.kind == sj.Reshuffle {
		return "sj-0"
	}
	return ""
}

func (m *jobModel) ended() bool {
	return m.status == sj.Done || m.status == sj.Failed || m.status == sj.Cancelled
}

func (m *jobModel) inFlight() bool {
	return m.status == sj.Dispatched || m.status == sj.Acknowledged || m.status == sj.CancelRequested
}

func (m *jobModel) tick(t *rapid.T) time.Time {
	m.now = m.now.Add(time.Duration(rapid.IntRange(1, 600).Draw(t, "secs")) * time.Second)
	return m.now
}

// plcAt is a PLC timestamp: zero (the fact did not come from a telegram) or the PLC's own clock.
func plcAt(t *rapid.T, at time.Time) time.Time {
	if rapid.IntRange(0, 3).Draw(t, "plcZero") == 0 {
		return time.Time{}
	}
	return at.Add(-time.Duration(rapid.IntRange(0, 999).Draw(t, "plcLag")) * time.Millisecond)
}

func (m *jobModel) wantState() sj.State {
	return sj.State{ID: "sj-1", AsrsID: "ASRS1", Aisle: 2, Kind: m.kind, ContainerID: "C-1", PortID: m.port(),
		Reference: m.reference, ParentID: m.parent(), From: m.from, To: m.to, Status: m.status, Reason: m.reason,
		PLCReason: m.plcReason, TelegramID: m.telegram, CancelTelegramID: m.cancelID, Acked: m.acked, Seq: m.seq,
		AcceptedAt: jobT0, EndedAt: m.endedAt}
}

// expect checks a call's error against the model's prediction (nil = accepted) and, when the call
// is refused, that it published nothing; the state comparison in check then proves it changed
// nothing.
func (m *jobModel) expect(t *rapid.T, name string, err, want error, evs []any) {
	switch {
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s from %s: got %v, want %v", name, m.status, err, want)
	case want != nil && evs != nil:
		t.Fatalf("%s from %s was refused but published %v", name, m.status, evs)
	case want == nil && err != nil:
		t.Fatalf("%s from %s: %v", name, m.status, err)
	case want != nil:
		m.cov.reached("refused:" + name)
	}
}

func (m *jobModel) end(s sj.Status, r sj.Reason, plcReason string, at time.Time) {
	m.status, m.reason, m.plcReason, m.endedAt = s, r, plcReason, at
}

// failedEvents is what a failure publishes: StorageJobFailed for an external job, nothing for an
// internal reshuffle.
func (m *jobModel) failedEvents(plc time.Time) []any {
	if m.kind == sj.Reshuffle {
		return nil
	}
	return []any{sj.StorageJobFailed{JobID: "sj-1", AsrsID: "ASRS1", Kind: m.kind, ContainerID: "C-1", PortID: m.port(),
		Reference: m.reference, Reason: m.reason, PLCReason: m.plcReason, At: m.endedAt, PLCTime: plc, AcceptedAt: jobT0}}
}

func sameEvents(t *rapid.T, name string, got, want []any) {
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s published\n got %#v\nwant %#v", name, got, want)
	}
}

func (m *jobModel) locate(t *rapid.T) {
	m.doLocate(t, rapid.SampledFrom([]layout.Position{{}, jobPos(1, 1, 1), jobPos(4, 9, 2)}).Draw(t, "from"))
}

func (m *jobModel) doLocate(t *rapid.T, from layout.Position) {
	err := m.j.Locate(from)
	if m.kind != sj.Retrieve || m.status != sj.Queued {
		m.expect(t, "locate", err, sj.ErrInvalidTransition, nil)
		return
	}
	m.expect(t, "locate", err, nil, nil)
	m.from = from
}

func (m *jobModel) dispatch(t *rapid.T) {
	m.doDispatch(t, rapid.SampledFrom([]string{"", "tg-a", "tg-b"}).Draw(t, "telegram"))
}

func (m *jobModel) doDispatch(t *rapid.T, id string) {
	err := m.j.Dispatch(id)
	if m.status != sj.Queued || id == "" || (m.kind == sj.Retrieve && m.from.IsZero()) {
		m.expect(t, "dispatch", err, sj.ErrInvalidTransition, nil)
		return
	}
	m.expect(t, "dispatch", err, nil, nil)
	m.status, m.telegram = sj.Dispatched, id
}

func (m *jobModel) acknowledge(t *rapid.T) {
	err := m.j.Acknowledge()
	switch m.status {
	case sj.Dispatched:
		m.expect(t, "acknowledge", err, nil, nil)
		m.status, m.acked = sj.Acknowledged, true
	case sj.Acknowledged, sj.CancelRequested: // during a cancel request the ACK is only recorded
		m.expect(t, "acknowledge", err, nil, nil)
		m.acked = true
	default:
		m.expect(t, "acknowledge", err, sj.ErrInvalidTransition, nil)
	}
}

func (m *jobModel) completeMotion(t *rapid.T) {
	before := m.now
	at := m.tick(t)
	plc := plcAt(t, at)
	evs, err := m.j.CompleteMotion(at, plc)
	if !m.inFlight() {
		m.now = before
		m.expect(t, "completeMotion", err, sj.ErrInvalidTransition, evs)
		return
	}
	m.expect(t, "completeMotion", err, nil, nil)
	var want []any
	switch m.kind {
	case sj.Retrieve: // the retrieve waits for its PORT_ARRIVAL and publishes nothing yet
		m.status = sj.AwaitingArrival
	case sj.Store:
		m.end(sj.Done, "", "", at)
		want = []any{sj.ContainerStored{JobID: "sj-1", AsrsID: "ASRS1", ContainerID: "C-1", PortID: "IN2",
			Reference: m.reference, At: at, PLCTime: plc, AcceptedAt: jobT0}}
	default: // a reshuffle is internal: DONE, silently
		m.end(sj.Done, "", "", at)
	}
	sameEvents(t, "completeMotion", evs, want)
}

func (m *jobModel) present(t *rapid.T) {
	m.doPresent(t, rapid.SampledFrom([]string{"", "C-1", "C-9"}).Draw(t, "scanned"))
}

func (m *jobModel) doPresent(t *rapid.T, scanned string) {
	before := m.now
	at := m.tick(t)
	plc := plcAt(t, at)
	evs, err := m.j.Present(scanned, at, plc)
	if m.status != sj.AwaitingArrival {
		m.now = before
		m.expect(t, "present", err, sj.ErrInvalidTransition, evs)
		return
	}
	m.expect(t, "present", err, nil, nil)
	m.end(sj.Done, "", "", at)
	scan := map[string]sj.ScanResult{"": sj.ScanNoRead, "C-1": sj.ScanRead, "C-9": sj.ScanMismatch}[scanned]
	m.cov.reached("scan:" + string(scan))
	sameEvents(t, "present", evs, []any{sj.ContainerPresentedAtPort{JobID: "sj-1", AsrsID: "ASRS1", ContainerID: "C-1",
		PortID: "OUT2", Reference: m.reference, Scan: scan, ScannedContainerID: scanned, At: at, PLCTime: plc, AcceptedAt: jobT0}})
}

var jobReasons = []sj.Reason{sj.ReasonEquipmentFault, sj.ReasonEquipmentUnreachable, sj.ReasonCommandRefused,
	sj.ReasonStorageMapMismatch, sj.ReasonReshuffleFailed, sj.ReasonNoReshufflePosition}

func (m *jobModel) fail(t *rapid.T) {
	before := m.now
	at := m.tick(t)
	f := sj.Failure{Reason: rapid.SampledFrom(jobReasons).Draw(t, "reason"),
		PLCReason: rapid.SampledFrom([]string{"", "E42"}).Draw(t, "plcReason"), At: at, PLCTime: plcAt(t, at)}
	evs, err := m.j.Fail(f)
	if m.ended() {
		m.now = before
		m.expect(t, "fail", err, sj.ErrJobEnded, evs)
		return
	}
	m.expect(t, "fail", err, nil, nil)
	m.end(sj.Failed, f.Reason, f.PLCReason, at)
	sameEvents(t, "fail", evs, m.failedEvents(f.PLCTime))
}

func (m *jobModel) requestCancel(t *rapid.T) {
	m.doRequestCancel(t, rapid.SampledFrom([]string{"", "cx-a", "cx-b"}).Draw(t, "cancelTelegram"))
}

func (m *jobModel) doRequestCancel(t *rapid.T, id string) {
	before := m.now
	at := m.tick(t)
	immediate, evs, err := m.j.RequestCancel(id, at)
	if immediate != (m.status == sj.Queued) {
		t.Fatalf("RequestCancel from %s: immediate=%v, want %v", m.status, immediate, m.status == sj.Queued)
	}
	switch {
	case m.status == sj.Queued: // cancelled at once
		m.expect(t, "requestCancel", err, nil, nil)
		m.end(sj.Cancelled, sj.ReasonCancelled, "", at)
		sameEvents(t, "requestCancel", evs, m.failedEvents(time.Time{}))
		return
	case (m.status == sj.Dispatched || m.status == sj.Acknowledged) && id != "":
		m.expect(t, "requestCancel", err, nil, nil)
		m.status, m.cancelID = sj.CancelRequested, id
	case m.status == sj.CancelRequested: // a repeated request keeps the first
		m.expect(t, "requestCancel", err, nil, nil)
		m.cov.reached("requestCancel:repeated")
	case m.status == sj.Dispatched || m.status == sj.Acknowledged:
		m.expect(t, "requestCancel", err, sj.ErrInvalidTransition, evs)
	case m.status == sj.AwaitingArrival:
		m.expect(t, "requestCancel", err, sj.ErrNotCancellable, evs)
	default:
		m.expect(t, "requestCancel", err, sj.ErrJobEnded, evs)
	}
	m.now = before
	sameEvents(t, "requestCancel", evs, nil)
}

func (m *jobModel) confirmCancel(t *rapid.T) {
	before := m.now
	at := m.tick(t)
	evs, err := m.j.ConfirmCancel(at)
	if m.status != sj.CancelRequested {
		m.now = before
		m.expect(t, "confirmCancel", err, sj.ErrInvalidTransition, evs)
		return
	}
	m.expect(t, "confirmCancel", err, nil, nil)
	m.end(sj.Cancelled, sj.ReasonCancelled, "", at)
	sameEvents(t, "confirmCancel", evs, m.failedEvents(time.Time{}))
}

func (m *jobModel) revertCancel(t *rapid.T) {
	err := m.j.RevertCancel()
	if m.status != sj.CancelRequested {
		m.expect(t, "revertCancel", err, sj.ErrInvalidTransition, nil)
		return
	}
	m.expect(t, "revertCancel", err, nil, nil)
	m.status, m.cancelID = sj.Dispatched, ""
	if m.acked { // the command's ACK already came: back to ACKNOWLEDGED, not DISPATCHED
		m.status = sj.Acknowledged
	}
	m.cov.reached("revert:" + string(m.status))
}

func (m *jobModel) assignSeq(t *rapid.T) {
	seq := rapid.SampledFrom([]int64{0, 1, 2, 1 << 40}).Draw(t, "seq")
	m.j.AssignSeq(seq)
	if m.seq == 0 { // only the first assignment counts
		m.seq = seq
	}
}

// advance runs one legal next command of the happy and the cancel paths, through the same checked
// methods, so the generator reaches the deep states (AWAITING_ARRIVAL, a refused CANCEL) at rapid's
// default 100 checks.
func (m *jobModel) advance(t *rapid.T) {
	m.tg++
	tg := fmt.Sprintf("tg-%d", m.tg)
	var next []func()
	switch m.status {
	case sj.Queued:
		if m.kind == sj.Retrieve && m.from.IsZero() {
			next = append(next, func() { m.doLocate(t, jobPos(2, 3, 2)) })
		} else {
			next = append(next, func() { m.doDispatch(t, tg) })
		}
	case sj.Dispatched, sj.Acknowledged:
		next = append(next, func() { m.acknowledge(t) }, func() { m.completeMotion(t) }, func() { m.doRequestCancel(t, "cx-"+tg) })
	case sj.CancelRequested:
		next = append(next, func() { m.acknowledge(t) }, func() { m.revertCancel(t) }, func() { m.confirmCancel(t) },
			func() { m.completeMotion(t) }, func() { m.doRequestCancel(t, "cx-again") })
	case sj.AwaitingArrival:
		next = append(next, func() { m.present(t) })
	default:
		return
	}
	next[rapid.IntRange(0, len(next)-1).Draw(t, "next")]()
}

// check compares the whole persisted state with the model, the derived predicates with the
// lifecycle table, and requires Rehydrate(State()) to be the same job.
func (m *jobModel) check(t *rapid.T) {
	want := m.wantState()
	if got := m.j.State(); got != want {
		t.Fatalf("job state\n got %+v\nwant %+v", got, want)
	}
	view := [3]bool{m.j.Open(), m.j.InFlight(), m.j.External()}
	if wantView := [3]bool{!m.ended(), m.inFlight(), m.kind != sj.Reshuffle}; view != wantView {
		t.Fatalf("status %s: Open/InFlight/External = %v, want %v", m.status, view, wantView)
	}
	getters := sj.State{ID: m.j.ID(), AsrsID: m.j.AsrsID(), Aisle: m.j.Aisle(), Kind: m.j.Kind(), ContainerID: m.j.ContainerID(),
		PortID: m.j.PortID(), Reference: m.j.Reference(), ParentID: m.j.ParentID(), From: m.j.From(), To: m.j.To(),
		Status: m.j.Status(), Reason: m.j.Reason(), PLCReason: m.j.PLCReason(), TelegramID: m.j.TelegramID(),
		CancelTelegramID: m.j.CancelTelegramID(), Acked: m.j.Acked(), Seq: m.j.Seq(), AcceptedAt: m.j.AcceptedAt(), EndedAt: m.j.EndedAt()}
	if getters != want {
		t.Fatalf("getters\n got %+v\nwant %+v", getters, want)
	}
	if back := sj.Rehydrate(m.j.State()).State(); back != want {
		t.Fatalf("Rehydrate(State())\n got %+v\nwant %+v", back, want)
	}
}

func (m *jobModel) labels() []string {
	out := []string{string(m.status), string(m.kind) + "/" + string(m.status)}
	if m.status == sj.CancelRequested {
		out = append(out, fmt.Sprintf("CANCEL_REQUESTED/acked=%v", m.acked))
	}
	return out
}

// jobFleet runs one job of each kind side by side; every action picks one of them.
type jobFleet struct{ jobs []*jobModel }

func (f *jobFleet) on(act func(*jobModel, *rapid.T)) func(*rapid.T) {
	return func(t *rapid.T) { act(f.jobs[rapid.IntRange(0, len(f.jobs)-1).Draw(t, "job")], t) }
}

func (f *jobFleet) check(t *rapid.T) {
	for _, m := range f.jobs {
		m.check(t)
	}
}

func (f *jobFleet) labels() []string {
	var out []string
	for _, m := range f.jobs {
		out = append(out, m.labels()...)
	}
	return out
}

func runJobModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		f := &jobFleet{}
		for _, k := range []sj.Kind{sj.Store, sj.Retrieve, sj.Reshuffle} {
			m := newJobModel(t, cov, k)
			// Warm-up: a few legal next commands, checked like any other step, so that most runs start
			// the random phase from a dispatched, acknowledged or cancel-pending job.
			for range rapid.IntRange(0, 4).Draw(t, "warmUp") {
				m.advance(t)
				m.check(t)
				cov.reached(m.labels()...)
			}
			f.jobs = append(f.jobs, m)
		}
		adv := f.on((*jobModel).advance)
		cov.repeat(t, map[string]func(*rapid.T){
			"locate": f.on((*jobModel).locate), "dispatch": f.on((*jobModel).dispatch), "acknowledge": f.on((*jobModel).acknowledge),
			"completeMotion": f.on((*jobModel).completeMotion), "present": f.on((*jobModel).present), "fail": f.on((*jobModel).fail),
			"requestCancel": f.on((*jobModel).requestCancel), "confirmCancel": f.on((*jobModel).confirmCancel),
			"revertCancel": f.on((*jobModel).revertCancel), "assignSeq": f.on((*jobModel).assignSeq),
			"advance": adv, "advance2": adv, "advance3": adv, "advance4": adv,
		}, f.check, f.labels)
	})
}

// TestStorageJobModelProp drives one job of each kind, side by side, through random telegram-level calls, legal
// and illegal for the current status, and checks it against the lifecycle model: every accepted
// call moves the job exactly as the table says; every refused call answers the documented error
// (ErrInvalidTransition, ErrNotCancellable, ErrJobEnded), publishes nothing and changes nothing;
// every published event equals, field for field, the one the model predicts (a store's
// ContainerStored, a retrieve's ContainerPresentedAtPort with the scan result, an external job's
// StorageJobFailed; a reshuffle is internal and silent); an ended job never changes again; a
// refused CANCEL returns to ACKNOWLEDGED only when the command was acknowledged; AssignSeq only
// counts once; and Rehydrate(State()) is the same job.
func TestStorageJobModelProp(t *testing.T) { runJobModel(t, nil) }

// TestStorageJobModelPropCoverage: at rapid's default 100 checks the generator runs every command,
// reaches every status (per kind where it matters), both kinds of a pending cancel and of a
// reverted one, every scan result, and every refusal.
func TestStorageJobModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runJobModel(t, cov)
	cov.require(t, "DISPATCHED", "ACKNOWLEDGED", "CANCEL_REQUESTED", "AWAITING_ARRIVAL", "DONE", "FAILED", "CANCELLED",
		"STORE/DONE", "RETRIEVE/DONE", "RESHUFFLE/DONE", "RESHUFFLE/CANCELLED", "RESHUFFLE/FAILED",
		"CANCEL_REQUESTED/acked=true", "CANCEL_REQUESTED/acked=false", "revert:ACKNOWLEDGED", "revert:DISPATCHED",
		"requestCancel:repeated", "scan:READ", "scan:NO_READ", "scan:MISMATCH",
		"refused:locate", "refused:dispatch", "refused:acknowledge", "refused:completeMotion", "refused:present",
		"refused:fail", "refused:requestCancel", "refused:confirmCancel", "refused:revertCancel")
}
