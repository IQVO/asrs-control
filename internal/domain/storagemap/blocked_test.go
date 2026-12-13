package storagemap_test

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

var blockedAt = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func blk(id, reason string) storagemap.Block {
	return storagemap.Block{ID: id, StorageJobID: "sj-" + id, Reason: reason, BlockedAt: blockedAt}
}

func TestABlockedPositionIsNotFreeAndNeverAssigned(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	if !m.Block(at(1, 1, 2), blk("b1", "POSITION_OCCUPIED")) {
		t.Fatal("Block must report a change the first time")
	}
	if m.Block(at(1, 1, 2), blk("b2", "POSITION_OCCUPIED")) {
		t.Fatal("blocking a blocked position again changes nothing")
	}
	if !m.Blocked(at(1, 1, 2)) || m.Blocked(at(1, 2, 2)) {
		t.Fatal("Blocked reports the wrong positions")
	}
	if got := m.Free(); got != 3 {
		t.Fatalf("Free = %d, want 3 (one of four positions blocked)", got)
	}
	for i, c := range []string{"A", "B", "C"} {
		p, err := m.ReserveStore("s"+c, c, storagemap.Slow)
		if err != nil {
			t.Fatalf("store %d: %v", i, err)
		}
		if p == at(1, 1, 2) {
			t.Fatalf("a store was assigned the blocked position %s", p)
		}
		if err := m.CompleteStore("s"+c, c, p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.ReserveStore("sD", "D", storagemap.Slow); !errors.Is(err, storagemap.ErrNoFreePosition) {
		t.Fatalf("the blocked position must never be assigned, got %v", err)
	}
}

func TestABackPositionBehindABlockedFrontIsNotAssigned(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 1, 1), blk("b1", "POSITION_BLOCKED"))
	p, err := m.ReserveStore("s1", "A", storagemap.Slow)
	if err != nil {
		t.Fatal(err)
	}
	if p.Slot == 1 {
		t.Fatalf("assigned %s behind a blocked front", p)
	}
}

func TestAnOccupiedBlockedPositionCountsOnce(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	// A SLOW store lands at a back, so blocking it takes out no back behind it.
	p := stored(t, m, "s1", "A", storagemap.Slow)
	m.Block(p, blk("b1", "CONTAINER_NOT_AT_POSITION"))
	if got := m.Free(); got != 3 {
		t.Fatalf("Free = %d, want 3 (the blocked position is already occupied)", got)
	}
}

func TestReleaseByIDFreesThePositionAndRefusesAnUnknownBlock(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 2, 1), blk("b1", "POSITION_OCCUPIED"))
	got, err := m.Release("b1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "b1" || got.StorageJobID != "sj-b1" || got.Reason != "POSITION_OCCUPIED" || !got.BlockedAt.Equal(blockedAt) {
		t.Fatalf("Release returned %+v", got)
	}
	if m.Blocked(at(1, 2, 1)) || m.Free() != 4 || len(m.Blocks()) != 0 {
		t.Fatal("a released position is free again")
	}
	if _, err := m.Release("b1"); !errors.Is(err, storagemap.ErrBlockNotFound) {
		t.Fatalf("Release of a released block = %v, want ErrBlockNotFound", err)
	}
}

func TestBlocksListsEveryBlockOldestFirstWithoutItsPosition(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	later := blk("b2", "POSITION_BLOCKED")
	later.BlockedAt = blockedAt.Add(time.Minute)
	m.Block(at(1, 2, 2), later)
	m.Block(at(1, 1, 1), blk("b1", "POSITION_OCCUPIED"))
	bs := m.Blocks()
	if len(bs) != 2 || bs[0].ID != "b1" || bs[1].ID != "b2" {
		t.Fatalf("Blocks = %+v, want b1 then b2", bs)
	}
	if !m.HasBlock("b2") || m.HasBlock("nope") {
		t.Fatal("HasBlock reports the wrong blocks")
	}
}

func TestBlockRefusesAPositionOutsideTheAisleOrAnIncompleteBlock(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	if m.Block(layout.Position{Aisle: 2, Level: 1, Slot: 1, Depth: 1}, blk("b1", "X")) || m.Block(layout.Position{}, blk("b2", "X")) {
		t.Fatal("a position outside the aisle cannot be blocked")
	}
	if m.Block(at(1, 1, 1), storagemap.Block{ID: "b3", Reason: "X"}) || m.Block(at(1, 1, 1), blk("", "X")) || m.Block(at(1, 1, 1), blk("b4", "")) {
		t.Fatal("a block needs an id, a job id and a reason")
	}
}

func TestTheBlocksSurviveASnapshot(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 2, 2), blk("b1", "POSITION_OCCUPIED"))
	s := m.Snapshot()
	if s.Blocked[at(1, 2, 2)] != blk("b1", "POSITION_OCCUPIED") {
		t.Fatalf("Snapshot.Blocked = %v", s.Blocked)
	}
	r, err := storagemap.Rehydrate(tiny(), s)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Blocked(at(1, 2, 2)) || r.Free() != 3 || !r.HasBlock("b1") {
		t.Fatal("the rehydrated map lost its block")
	}
	s.Blocked = map[layout.Position]storagemap.Block{{Aisle: 1, Level: 9, Slot: 1, Depth: 1}: blk("b1", "X")}
	if _, err := storagemap.Rehydrate(tiny(), s); !errors.Is(err, storagemap.ErrCorruptSnapshot) {
		t.Fatalf("a block outside the layout = %v, want ErrCorruptSnapshot", err)
	}
	s.Blocked = map[layout.Position]storagemap.Block{at(1, 1, 1): blk("b1", "")}
	if _, err := storagemap.Rehydrate(tiny(), s); !errors.Is(err, storagemap.ErrCorruptSnapshot) {
		t.Fatalf("a block without a reason = %v, want ErrCorruptSnapshot", err)
	}
	s.Blocked = map[layout.Position]storagemap.Block{at(1, 1, 1): blk("b1", "X"), at(1, 2, 1): blk("b1", "X")}
	if _, err := storagemap.Rehydrate(tiny(), s); !errors.Is(err, storagemap.ErrCorruptSnapshot) {
		t.Fatalf("two positions under one block id = %v, want ErrCorruptSnapshot", err)
	}
}

func TestAMapWithoutABlockedSetRehydrates(t *testing.T) {
	s := storagemap.New(tiny(), 1).Snapshot()
	s.Blocked = nil
	m, err := storagemap.Rehydrate(tiny(), s)
	if err != nil || m.Free() != 4 {
		t.Fatalf("Rehydrate(no blocked set) = %v, free %d", err, m.Free())
	}
}

func TestBlocksAtTheSameTimeAreOrderedByID(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 2, 1), blk("b9", "X"))
	m.Block(at(1, 1, 1), blk("b1", "X"))
	m.Block(at(1, 2, 2), blk("b5", "X"))
	bs := m.Blocks()
	if len(bs) != 3 || bs[0].ID != "b1" || bs[1].ID != "b5" || bs[2].ID != "b9" {
		t.Fatalf("Blocks = %+v, want b1, b5, b9", bs)
	}
}

func TestABackPositionIsUnreachableBehindABlockedFrontButAFrontIsNotByItsBack(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 1, 1), blk("b1", "X"))
	if !m.Unreachable(at(1, 1, 2)) {
		t.Fatal("a back position behind a blocked front is unreachable")
	}
	m2 := storagemap.New(tiny(), 1)
	m2.Block(at(1, 1, 2), blk("b2", "X"))
	if m2.Unreachable(at(1, 1, 1)) || !m2.Unreachable(at(1, 1, 2)) {
		t.Fatal("a front is reachable when only its back is blocked")
	}
}

func TestBlockingAnEmptyFrontAlsoTakesItsEmptyBackOutOfTheFreeCount(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 1, 1), blk("b1", "POSITION_BLOCKED"))
	if got, want := m.Free(), tiny().PositionsPerAisle()-2; got != want {
		t.Fatalf("Free = %d, want %d (the blocked front and the back behind it)", got, want)
	}
	occupiedBack := storagemap.New(tiny(), 1)
	p := stored(t, occupiedBack, "s1", "A", storagemap.Slow)
	occupiedBack.Block(p.Front(), blk("b2", "POSITION_BLOCKED"))
	if got, want := occupiedBack.Free(), tiny().PositionsPerAisle()-2; got != want {
		t.Fatalf("Free = %d, want %d (an occupied back is counted once)", got, want)
	}
}

func TestAssignNeverReturnsTheBackBehindABlockedEmptyFront(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 1, 1), blk("b1", "POSITION_BLOCKED"))
	for i := 0; i < 3; i++ {
		p, err := m.Assign(storagemap.Slow, nil)
		if err != nil {
			break
		}
		if p == at(1, 1, 2) {
			t.Fatalf("Assign #%d returned the back %s behind the blocked front", i, p)
		}
		if _, err := m.ReserveStore("s"+strconv.Itoa(i), "C"+strconv.Itoa(i), storagemap.Slow); err != nil {
			break
		}
	}
}

func TestADuplicateBlockIDAtAnotherPositionIsRefused(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	if !m.Block(at(1, 1, 2), blk("x", "POSITION_OCCUPIED")) {
		t.Fatal("the first block is taken")
	}
	if m.Block(at(1, 2, 2), blk("x", "POSITION_OCCUPIED")) {
		t.Fatal("a second position under the same block id must be refused")
	}
	if bs := m.Blocks(); len(bs) != 1 || m.Blocked(at(1, 2, 2)) {
		t.Fatalf("Blocks = %+v, want the one entry", bs)
	}
}

func TestBlockAtNamesTheBlockOfAPositionOnly(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 1, 1), blk("b1", "POSITION_BLOCKED"))
	if b, ok := m.BlockAt(at(1, 1, 1)); !ok || b.ID != "b1" {
		t.Fatalf("BlockAt(blocked) = %+v, %v", b, ok)
	}
	if b, ok := m.BlockAt(at(1, 1, 2)); ok || b.ID != "" {
		t.Fatalf("BlockAt(not blocked) = %+v, %v", b, ok)
	}
}
