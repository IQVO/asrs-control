package storagejob

import (
	"errors"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/domain/layout"
)

var propT0 = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

// propPos is a rack position of aisle 1.
func propPos(level, slot, depth int) layout.Position {
	return layout.Position{Aisle: 1, Level: level, Slot: slot, Depth: depth}
}

// newPropJob builds a queued job of kind k.
func newPropJob(k Kind) (*Job, error) {
	spec := Spec{ID: "sj-1", AsrsID: "ASRS1", Aisle: 1, ContainerID: "C-1", At: propT0}
	switch k {
	case Store:
		spec.PortID, spec.To = "IN1", propPos(1, 1, 1)
		return NewStore(spec)
	case Retrieve:
		spec.PortID = "OUT1"
		return NewRetrieve(spec)
	default:
		spec.ParentID, spec.From, spec.To = "sj-0", propPos(1, 1, 1), propPos(1, 2, 1)
		return NewReshuffle(spec)
	}
}

func isEnded(s Status) bool { return s == Done || s == Failed || s == Cancelled }

// jobModel is the oracle for a StorageJob: the status table of the lifecycle written out
// independently of the aggregate (job.go and transitions.go), advanced by the same calls.
type jobModel struct {
	j        *Job
	kind     Kind
	status   Status
	acked    bool
	located  bool
	ended    bool
	telegram string
	cancelID string
	at       time.Time
}

func (m *jobModel) tick() time.Time {
	m.at = m.at.Add(time.Second)
	return m.at
}

// refused checks a refused call: the right error and no state change.
func (m *jobModel) refused(t *rapid.T, name string, err, want error) {
	if !errors.Is(err, want) {
		t.Fatalf("%s from %s: got %v, want %v", name, m.status, err, want)
	}
}

func (m *jobModel) accepted(t *rapid.T, name string, err error) {
	if err != nil {
		t.Fatalf("%s from %s: %v", name, m.status, err)
	}
}

func (m *jobModel) locate(t *rapid.T) {
	err := m.j.Locate(propPos(rapid.IntRange(1, 3).Draw(t, "level"), rapid.IntRange(1, 3).Draw(t, "slot"), 1))
	if m.kind != Retrieve || m.status != Queued {
		m.refused(t, "locate", err, ErrInvalidTransition)
		return
	}
	m.accepted(t, "locate", err)
	m.located = true
}

func (m *jobModel) dispatch(t *rapid.T) {
	id := rapid.SampledFrom([]string{"", "tg-1", "tg-2"}).Draw(t, "telegram")
	err := m.j.Dispatch(id)
	if m.status != Queued || id == "" || (m.kind == Retrieve && !m.located) {
		m.refused(t, "dispatch", err, ErrInvalidTransition)
		return
	}
	m.accepted(t, "dispatch", err)
	m.status, m.telegram = Dispatched, id
}

func (m *jobModel) acknowledge(t *rapid.T) {
	err := m.j.Acknowledge()
	switch m.status {
	case Dispatched:
		m.accepted(t, "acknowledge", err)
		m.status, m.acked = Acknowledged, true
	case Acknowledged, CancelRequested:
		m.accepted(t, "acknowledge", err)
		m.acked = true
	default:
		m.refused(t, "acknowledge", err, ErrInvalidTransition)
	}
}

func (m *jobModel) completeMotion(t *rapid.T) {
	at := m.tick()
	evs, err := m.j.CompleteMotion(at, at)
	if m.status != Dispatched && m.status != Acknowledged && m.status != CancelRequested {
		m.refused(t, "completeMotion", err, ErrInvalidTransition)
		return
	}
	m.accepted(t, "completeMotion", err)
	switch m.kind {
	case Retrieve:
		m.status = AwaitingArrival
		if len(evs) != 0 {
			t.Fatalf("a retrieve's JOB_DONE publishes nothing yet, got %v", evs)
		}
	case Store:
		m.status, m.ended = Done, true
		if len(evs) != 1 {
			t.Fatalf("a store's JOB_DONE publishes exactly ContainerStored, got %v", evs)
		}
		if _, ok := evs[0].(ContainerStored); !ok {
			t.Fatalf("a store's JOB_DONE published %T", evs[0])
		}
	default:
		m.status, m.ended = Done, true
		if len(evs) != 0 {
			t.Fatalf("a reshuffle is internal and publishes nothing, got %v", evs)
		}
	}
}

func (m *jobModel) present(t *rapid.T) {
	scanned := rapid.SampledFrom([]string{"", "C-1", "C-9"}).Draw(t, "scanned")
	at := m.tick()
	evs, err := m.j.Present(scanned, at, at)
	if m.status != AwaitingArrival {
		m.refused(t, "present", err, ErrInvalidTransition)
		return
	}
	m.accepted(t, "present", err)
	m.status, m.ended = Done, true
	want := map[string]ScanResult{"": ScanNoRead, "C-1": ScanRead, "C-9": ScanMismatch}[scanned]
	if len(evs) != 1 {
		t.Fatalf("PORT_ARRIVAL publishes exactly one event, got %v", evs)
	}
	if p, ok := evs[0].(ContainerPresentedAtPort); !ok || p.Scan != want {
		t.Fatalf("PORT_ARRIVAL scanned %q published %+v, want scan %s", scanned, evs[0], want)
	}
}

func (m *jobModel) fail(t *rapid.T) {
	at := m.tick()
	evs, err := m.j.Fail(Failure{Reason: ReasonEquipmentFault, PLCReason: "X", At: at})
	if m.ended {
		m.refused(t, "fail", err, ErrJobEnded)
		return
	}
	m.accepted(t, "fail", err)
	m.status, m.ended = Failed, true
	m.checkFailedEvents(t, evs, ReasonEquipmentFault)
}

// checkFailedEvents: an external job's failure publishes StorageJobFailed with the reason; a
// reshuffle's (internal) publishes nothing.
func (m *jobModel) checkFailedEvents(t *rapid.T, evs []any, reason Reason) {
	if m.kind == Reshuffle {
		if len(evs) != 0 {
			t.Fatalf("an internal job's failure publishes nothing, got %v", evs)
		}
		return
	}
	if len(evs) != 1 {
		t.Fatalf("an external job's failure publishes exactly one event, got %v", evs)
	}
	if f, ok := evs[0].(StorageJobFailed); !ok || f.Reason != reason || f.JobID != "sj-1" {
		t.Fatalf("published %+v, want StorageJobFailed %s of sj-1", evs[0], reason)
	}
}

func (m *jobModel) requestCancel(t *rapid.T) {
	id := rapid.SampledFrom([]string{"", "cx-1"}).Draw(t, "cancelTelegram")
	immediate, evs, err := m.j.RequestCancel(id, m.tick())
	switch m.status {
	case Queued:
		m.accepted(t, "requestCancel", err)
		m.status, m.ended = Cancelled, true
		if !immediate {
			t.Fatal("a queued job's cancel is immediate")
		}
		m.checkFailedEvents(t, evs, ReasonCancelled)
	case Dispatched, Acknowledged:
		if id == "" {
			m.refused(t, "requestCancel", err, ErrInvalidTransition)
			return
		}
		m.accepted(t, "requestCancel", err)
		m.status, m.cancelID = CancelRequested, id
		if immediate || len(evs) != 0 {
			t.Fatalf("an in-flight cancel waits for the PLC: immediate=%v events=%v", immediate, evs)
		}
	case CancelRequested:
		m.accepted(t, "requestCancel", err)
		if immediate || len(evs) != 0 {
			t.Fatalf("a repeated cancel changes nothing: immediate=%v events=%v", immediate, evs)
		}
	case AwaitingArrival:
		m.refused(t, "requestCancel", err, ErrNotCancellable)
	default:
		m.refused(t, "requestCancel", err, ErrJobEnded)
	}
}

func (m *jobModel) confirmCancel(t *rapid.T) {
	evs, err := m.j.ConfirmCancel(m.tick())
	if m.status != CancelRequested {
		m.refused(t, "confirmCancel", err, ErrInvalidTransition)
		return
	}
	m.accepted(t, "confirmCancel", err)
	m.status, m.ended = Cancelled, true
	m.checkFailedEvents(t, evs, ReasonCancelled)
}

func (m *jobModel) revertCancel(t *rapid.T) {
	err := m.j.RevertCancel()
	if m.status != CancelRequested {
		m.refused(t, "revertCancel", err, ErrInvalidTransition)
		return
	}
	m.accepted(t, "revertCancel", err)
	m.status, m.cancelID = Dispatched, ""
	if m.acked {
		m.status = Acknowledged
	}
}

func (m *jobModel) check(t *rapid.T) {
	j := m.j
	if j.Status() != m.status || j.Acked() != m.acked || j.TelegramID() != m.telegram || j.CancelTelegramID() != m.cancelID {
		t.Fatalf("job is %s acked=%v tg=%q cancel=%q, model %s acked=%v tg=%q cancel=%q",
			j.Status(), j.Acked(), j.TelegramID(), j.CancelTelegramID(), m.status, m.acked, m.telegram, m.cancelID)
	}
	if j.Open() == isEnded(j.Status()) {
		t.Fatalf("Open()=%v in status %s", j.Open(), j.Status())
	}
	if j.InFlight() != (m.status == Dispatched || m.status == Acknowledged || m.status == CancelRequested) {
		t.Fatalf("InFlight()=%v in status %s", j.InFlight(), j.Status())
	}
	if isEnded(j.Status()) != !j.EndedAt().IsZero() {
		t.Fatalf("status %s but EndedAt %v: a job ends exactly once, with its end time", j.Status(), j.EndedAt())
	}
	if j.Status() == Cancelled && j.Reason() != ReasonCancelled {
		t.Fatalf("cancelled job carries reason %q", j.Reason())
	}
	if j.Status() == Done && j.Reason() != "" {
		t.Fatalf("done job carries reason %q", j.Reason())
	}
}

// TestStorageJobLifecycleProp drives a job of a random kind through random telegram-level calls
// and checks it against the model: only the documented transitions happen, a refused call
// changes nothing, an ended job never changes again, the events published are the ones the kind
// and the outcome call for (a reshuffle is internal and silent), and a refused CANCEL returns
// to the right status.
func TestStorageJobLifecycleProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.SampledFrom([]Kind{Store, Retrieve, Reshuffle}).Draw(t, "kind")
		j, err := newPropJob(kind)
		if err != nil {
			t.Fatalf("new %s: %v", kind, err)
		}
		m := &jobModel{j: j, kind: kind, status: Queued, at: propT0, located: kind != Retrieve}
		t.Repeat(map[string]func(*rapid.T){
			"locate": m.locate, "dispatch": m.dispatch, "acknowledge": m.acknowledge, "completeMotion": m.completeMotion,
			"present": m.present, "fail": m.fail, "requestCancel": m.requestCancel, "confirmCancel": m.confirmCancel,
			"revertCancel": m.revertCancel, "": m.check,
		})
	})
}

// TestReasonForPLCIsTotal: every PLC reason code maps to a known job reason (an unknown code is an
// equipment fault, never an empty or invented reason), and the three position-mismatch codes map
// to STORAGE_MAP_MISMATCH.
func TestReasonForPLCIsTotal(t *testing.T) {
	known := map[Reason]bool{ReasonContainerNotAtPort: true, ReasonStorageMapMismatch: true, ReasonPortOccupied: true, ReasonEquipmentFault: true}
	rapid.Check(t, func(t *rapid.T) {
		code := rapid.OneOf(rapid.String(), rapid.SampledFrom([]string{"CONTAINER_NOT_AT_PORT", "CONTAINER_NOT_AT_POSITION", "POSITION_OCCUPIED", "POSITION_BLOCKED", "PORT_OCCUPIED"})).Draw(t, "code")
		r := ReasonForPLC(code)
		if !known[r] {
			t.Fatalf("ReasonForPLC(%q) = %q, not a PLC-derived reason", code, r)
		}
		if (code == "POSITION_OCCUPIED" || code == "POSITION_BLOCKED" || code == "CONTAINER_NOT_AT_POSITION") && r != ReasonStorageMapMismatch {
			t.Fatalf("%s must be a storage map mismatch, got %s", code, r)
		}
	})
}

// TestRehydrateStateRoundTrips: a job rebuilt from its State is the same job, and AssignSeq only
// counts the first time.
func TestRehydrateStateRoundTrips(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.SampledFrom([]Kind{Store, Retrieve, Reshuffle}).Draw(t, "kind")
		j, err := newPropJob(kind)
		if err != nil {
			t.Fatal(err)
		}
		first := rapid.Int64Range(1, 1<<40).Draw(t, "first")
		second := rapid.Int64Range(1, 1<<40).Draw(t, "second")
		j.AssignSeq(first)
		j.AssignSeq(second)
		if j.Seq() != first {
			t.Fatalf("Seq %d after AssignSeq(%d) then AssignSeq(%d), want the first", j.Seq(), first, second)
		}
		if got := Rehydrate(j.State()).State(); got != j.State() {
			t.Fatalf("Rehydrate(State()) = %+v, want %+v", got, j.State())
		}
	})
}

// TestJobConstructorsRefuseInvalidSpecs: every constructor refuses a spec without its required
// ids / acceptance time with ErrInvalidJob, and accepts the valid one.
func TestJobConstructorsRefuseInvalidSpecs(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		kind := rapid.SampledFrom([]Kind{Store, Retrieve, Reshuffle}).Draw(t, "kind")
		spec := Spec{ID: "sj-1", AsrsID: "ASRS1", Aisle: 1, ContainerID: "C-1", At: propT0}
		switch kind {
		case Store:
			spec.PortID, spec.To = "IN1", propPos(1, 1, 1)
		case Retrieve:
			spec.PortID = "OUT1"
		default:
			spec.ParentID, spec.From, spec.To = "sj-0", propPos(1, 1, 1), propPos(1, 2, 1)
		}
		build := func(s Spec) error {
			var err error
			switch kind {
			case Store:
				_, err = NewStore(s)
			case Retrieve:
				_, err = NewRetrieve(s)
			default:
				_, err = NewReshuffle(s)
			}
			return err
		}
		if err := build(spec); err != nil {
			t.Fatalf("valid %s spec refused: %v", kind, err)
		}
		bad := spec
		switch rapid.IntRange(0, 4).Draw(t, "break") {
		case 0:
			bad.ID = ""
		case 1:
			bad.AsrsID = ""
		case 2:
			bad.ContainerID = ""
		case 3:
			bad.Aisle = rapid.IntRange(-3, 0).Draw(t, "aisle")
		default:
			bad.At = time.Time{}
		}
		if err := build(bad); !errors.Is(err, ErrInvalidJob) {
			t.Fatalf("%s spec %+v: got %v, want ErrInvalidJob", kind, bad, err)
		}
	})
}
