package usecases_test

import (
	"errors"
	"testing"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/application/usecases"
	"github.com/IQVO/asrs-control/internal/domain/capacity"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// mismatch fails a dispatched store with POSITION_OCCUPIED and returns the job.
func mismatch(h *harness) *storagejob.Job {
	a := h.store("A", "IN1")
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: a.ID(), Reason: "POSITION_OCCUPIED"})
	return a
}

func TestAMismatchRaisesStoragePositionBlockedWithAnOpaqueIDAndTheJob(t *testing.T) {
	h := newHarness(t, tinyLayout())
	a := mismatch(h)
	bs := eventsOf[storagemap.StoragePositionBlocked](h)
	if len(bs) != 1 || bs[0].BlockID == "" || bs[0].AsrsID != "ASRS1" || bs[0].StorageJobID != a.ID() ||
		bs[0].Reason != "POSITION_OCCUPIED" || !bs[0].At.Equal(h.clock.Now()) {
		t.Fatalf("blocked = %+v", bs)
	}
	list, err := h.svc.PositionBlocks(h.ctx, "ASRS1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != bs[0].BlockID || list[0].StorageJobID != a.ID() || list[0].Reason != "POSITION_OCCUPIED" {
		t.Fatalf("PositionBlocks = %+v", list)
	}
}

func TestReleasingABlockFreesThePositionInOneUnitOfWork(t *testing.T) {
	h := newHarness(t, tinyLayout())
	a := mismatch(h)
	id := eventsOf[storagemap.StoragePositionBlocked](h)[0].BlockID
	got, err := h.svc.ReleasePositionBlock(h.ctx, "ASRS1", id, "operator-7")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != id {
		t.Fatalf("released %+v", got)
	}
	us := eventsOf[storagemap.StoragePositionUnblocked](h)
	if len(us) != 1 || us[0].BlockID != id || us[0].AsrsID != "ASRS1" || us[0].By != "operator-7" || us[0].At.IsZero() {
		t.Fatalf("unblocked = %+v", us)
	}
	caps := eventsOf[capacity.AsrsCapacityChanged](h)
	if caps[len(caps)-1].PositionsFree != 4 {
		t.Fatalf("capacity after the release = %+v, want 4 free", caps[len(caps)-1])
	}
	if blockedAt(t, h, a.To()) {
		t.Fatal("the released position is still blocked")
	}
	if list, _ := h.svc.PositionBlocks(h.ctx, "ASRS1"); len(list) != 0 {
		t.Fatalf("PositionBlocks after the release = %+v", list)
	}
}

func TestReleasingAnUnknownBlockIsNotFound(t *testing.T) {
	h := newHarness(t, tinyLayout())
	if _, err := h.svc.ReleasePositionBlock(h.ctx, "ASRS1", "nope", ""); !errors.Is(err, usecases.ErrBlockNotFound) {
		t.Fatalf("err = %v, want ErrBlockNotFound", err)
	}
	if _, err := h.svc.PositionBlocks(h.ctx, "NOPE"); !errors.Is(err, usecases.ErrUnknownAsrs) {
		t.Fatalf("err = %v, want ErrUnknownAsrs", err)
	}
}
