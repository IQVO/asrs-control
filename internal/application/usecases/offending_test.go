package usecases_test

import (
	"testing"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/application/usecases"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

func pos(slot, depth int) layout.Position {
	return layout.Position{Aisle: 1, Level: 1, Slot: slot, Depth: depth}
}

// TestTheOffendingPositionFollowsTheJobKindAndThePLCReason pins which position a mismatch blocks.
// It follows the PLC's precheck (equipment emulator): POSITION_OCCUPIED is about the target,
// CONTAINER_NOT_AT_POSITION about the source, POSITION_BLOCKED about the front a back is reached through.
func TestTheOffendingPositionFollowsTheJobKindAndThePLCReason(t *testing.T) {
	from, to := pos(2, 2), pos(1, 2)
	cases := []struct {
		name   string
		kind   storagejob.Kind
		reason string
		want   layout.Position
	}{
		{"store occupied", storagejob.Store, "POSITION_OCCUPIED", to},
		{"store blocked", storagejob.Store, "POSITION_BLOCKED", to.Front()},
		{"store job done", storagejob.Store, "JOB_DONE_NOT_APPLICABLE", to},
		{"retrieve not at position", storagejob.Retrieve, "CONTAINER_NOT_AT_POSITION", from},
		{"retrieve blocked", storagejob.Retrieve, "POSITION_BLOCKED", from.Front()},
		{"retrieve job done", storagejob.Retrieve, "JOB_DONE_NOT_APPLICABLE", from},
		{"move not at position", storagejob.Reshuffle, "CONTAINER_NOT_AT_POSITION", from},
		{"move occupied", storagejob.Reshuffle, "POSITION_OCCUPIED", to},
		{"move job done", storagejob.Reshuffle, "JOB_DONE_NOT_APPLICABLE", from},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := storagemap.New(tinyLayout(), 1)
			if got := usecases.OffendingPosition(m, c.kind, c.reason, from, to); got != c.want {
				t.Fatalf("offending = %s, want %s", got, c.want)
			}
		})
	}
}

func TestAMovePositionBlockedBlocksTheFrontTheMapHasEmpty(t *testing.T) {
	s := storagemap.New(tinyLayout(), 1).Snapshot()
	s.Occupied[pos(2, 1)] = "C" // From's front holds C in the map; To's front is empty
	m, err := storagemap.Rehydrate(tinyLayout(), s)
	if err != nil {
		t.Fatal(err)
	}
	if got := usecases.OffendingPosition(m, storagejob.Reshuffle, "POSITION_BLOCKED", pos(2, 2), pos(1, 2)); got != pos(1, 1) {
		t.Fatalf("offending = %s, want To's empty front %s", got, pos(1, 1))
	}
	empty := storagemap.New(tinyLayout(), 1)
	if got := usecases.OffendingPosition(empty, storagejob.Reshuffle, "POSITION_BLOCKED", pos(2, 2), pos(1, 2)); got != pos(2, 1) {
		t.Fatalf("both fronts empty: offending = %s, want From's front %s", got, pos(2, 1))
	}
	if got := usecases.OffendingPosition(empty, storagejob.Reshuffle, "POSITION_BLOCKED", pos(2, 1), pos(1, 1)); got != pos(1, 1) {
		t.Fatalf("two fronts: offending = %s, want the target %s", got, pos(1, 1))
	}
}

// A MOVE that fails POSITION_OCCUPIED disagrees about its target; the source really holds C.
func TestAReshufflePositionOccupiedBlocksTheTargetAndKeepsTheSourceRetrievable(t *testing.T) {
	h := newHarness(t, tinyLayout())
	h.stored("A", "IN1") // S2-D2
	h.stored("B", "IN1") // S1-D2
	h.stored("C", "IN1") // S2-D1, in front of A
	h.down.Reset()
	h.retrieve("A")
	move := h.last()
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: move.JobID, Reason: "POSITION_OCCUPIED"})
	from, to := *move.From, *move.To
	if blockedAt(t, h, from) {
		t.Errorf("the source %s, which really holds C, was blocked", from)
	}
	if !blockedAt(t, h, to) {
		t.Errorf("the target %s the PLC reported occupied is not blocked", to)
	}
	if got := h.job(h.retrieve("C").ID()); got.Status() == storagejob.Failed {
		t.Errorf("a retrieve of C fails %s at once", got.Reason())
	}
}

// A STORE to a back failing POSITION_BLOCKED means the front is occupied: block the front.
func TestAStorePositionBlockedBlocksTheFrontAndTheNextStoresAvoidIt(t *testing.T) {
	h := newHarness(t, tinyLayout())
	a := h.store("A", "IN1")
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: a.ID(), Reason: "POSITION_BLOCKED"})
	to := a.To()
	if to.Depth != 2 {
		t.Fatalf("A was assigned %s, want a back", to)
	}
	if !blockedAt(t, h, to.Front()) || blockedAt(t, h, to) {
		t.Fatalf("blocked(front %s) = %v, blocked(back) = %v; want only the front", to.Front(), blockedAt(t, h, to.Front()), blockedAt(t, h, to))
	}
	j := h.store("B", "IN1")
	if j.To() == to.Front() || j.To() == to {
		t.Fatalf("store B assigned %s next to the blocked front", j.To())
	}
}

// A container behind a blocked front is where the map says: its retrieve waits for the release.
func TestARetrieveBehindABlockedFrontWaitsQueuedAndRunsOnceTheBlockIsReleased(t *testing.T) {
	h := newHarness(t, tinyLayout())
	h.stored("A", "IN1") // a back
	r := h.retrieve("A")
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: r.ID(), Reason: "POSITION_BLOCKED"})
	if !blockedAt(t, h, r.From().Front()) {
		t.Fatalf("the front %s of A is not blocked", r.From().Front())
	}
	again := h.retrieve("A")
	if got := h.job(again.ID()); got.Status() != storagejob.Queued {
		t.Fatalf("a retrieve behind a blocked front = %+v, want QUEUED", got.State())
	}
	id := eventsOf[storagemap.StoragePositionBlocked](h)[0].BlockID
	if _, err := h.svc.ReleasePositionBlock(h.ctx, "ASRS1", id, ""); err != nil {
		t.Fatal(err)
	}
	if got := h.job(again.ID()); got.Status() != storagejob.Dispatched {
		t.Fatalf("after the release the retrieve = %s, want DISPATCHED", got.Status())
	}
}
