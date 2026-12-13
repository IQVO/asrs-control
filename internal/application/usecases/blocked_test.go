package usecases_test

import (
	"testing"

	"github.com/IQVO/asrs-control/internal/adapters/outbound/memory"
	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/domain/capacity"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

func blockedAt(t *testing.T, h *harness, p layout.Position) bool {
	t.Helper()
	m, err := memory.NewStorageMaps(h.db).Get(h.ctx, tinyLayout(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return m.Blocked(p)
}

func TestAPositionOccupiedFailureBlocksTheStoreTargetAndTheNextStoreGoesElsewhere(t *testing.T) {
	h := newHarness(t, tinyLayout())
	a := h.store("A", "IN1")
	h.ackLast()
	before := len(eventsOf[capacity.AsrsCapacityChanged](h))
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: a.ID(), Reason: "POSITION_OCCUPIED"})
	if got := h.job(a.ID()); got.Reason() != storagejob.ReasonStorageMapMismatch {
		t.Fatalf("A = %+v", got.State())
	}
	if !blockedAt(t, h, a.To()) {
		t.Fatalf("the store target %s must be blocked", a.To())
	}
	caps := eventsOf[capacity.AsrsCapacityChanged](h)
	if len(caps) <= before || caps[len(caps)-1].PositionsFree != 3 {
		t.Fatalf("capacity after the block = %+v, want 3 free", caps)
	}
	b := h.store("B", "IN1")
	if b.To() == a.To() {
		t.Fatalf("the next store was assigned the blocked position %s", b.To())
	}
}

func TestAContainerNotAtPositionFailureBlocksTheRetrieveSource(t *testing.T) {
	h := newHarness(t, tinyLayout())
	h.stored("A", "IN1")
	r := h.retrieve("A")
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: r.ID(), Reason: "CONTAINER_NOT_AT_POSITION"})
	from := h.job(r.ID()).From()
	if !blockedAt(t, h, from) {
		t.Fatalf("the retrieve source %s must be blocked", from)
	}
	again := h.retrieve("A")
	if got := h.job(again.ID()); got.Status() != storagejob.Failed || got.Reason() != storagejob.ReasonStorageMapMismatch {
		t.Fatalf("a retrieve from a blocked position = %+v, want FAILED STORAGE_MAP_MISMATCH at once", got.State())
	}
}

func TestAnUnrelatedFailureBlocksNothing(t *testing.T) {
	h := newHarness(t, tinyLayout())
	a := h.store("A", "IN1")
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: a.ID(), Reason: "CONTAINER_NOT_AT_PORT"})
	if blockedAt(t, h, a.To()) {
		t.Fatal("only a storage map mismatch blocks a position")
	}
}

func TestAJobDoneTheMapCannotApplyBlocksThePosition(t *testing.T) {
	h := newHarness(t, tinyLayout())
	h.stored("A", "IN1")
	r := h.retrieve("A")
	h.ackLast()
	maps := memory.NewStorageMaps(h.db)
	m, err := maps.Get(h.ctx, tinyLayout(), 1)
	if err != nil {
		t.Fatal(err)
	}
	m.ReleaseRetrieve(r.ID(), "A")
	if _, err := m.CompleteRetrieve("A", r.From(), "OUT1"); err != nil { // the map now disagrees
		t.Fatal(err)
	}
	_ = m.Pickup("OUT1", "A")
	_ = maps.Save(h.ctx, "ASRS1", m)
	h.done(r.ID())
	if !blockedAt(t, h, r.From()) {
		t.Fatalf("the position %s the JOB_DONE disagreed about must be blocked", r.From())
	}
}

// presentOverUnconfirmed finishes a retrieve of A onto OUT1 while the map still holds prev there
// (prev's pickup was never confirmed) and returns the retrieve.
func presentOverUnconfirmed(t *testing.T, h *harness, prev string) *storagejob.Job {
	t.Helper()
	h.stored("A", "IN1")
	r := h.retrieve("A")
	h.ackLast()
	maps := memory.NewStorageMaps(h.db)
	m, err := maps.Get(h.ctx, tinyLayout(), 1)
	if err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	s.Presented["OUT1"] = prev
	m, err = storagemap.Rehydrate(tinyLayout(), s)
	if err != nil {
		t.Fatal(err)
	}
	_ = maps.Save(h.ctx, "ASRS1", m)
	h.done(r.ID())
	return r
}

func TestARetrieveOverAnUnconfirmedContainerRaisesTheDisplacedFact(t *testing.T) {
	h := newHarness(t, tinyLayout())
	r := presentOverUnconfirmed(t, h, "X")
	ds := eventsOf[storagejob.ContainerDisplacedAtPort](h)
	if len(ds) != 1 || ds[0].AsrsID != "ASRS1" || ds[0].PortID != "OUT1" || ds[0].DisplacedContainerID != "X" ||
		ds[0].ByJobID != r.ID() || ds[0].ByContainerID != "A" || !ds[0].At.Equal(h.clock.Now()) {
		t.Fatalf("displaced = %+v", ds)
	}
	m, _ := memory.NewStorageMaps(h.db).Get(h.ctx, tinyLayout(), 1)
	if m.Presented("OUT1") != "A" {
		t.Fatal("the PLC stays the physical truth: A is on the port")
	}
}
