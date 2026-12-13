package storagemap_test

import (
	"errors"
	"testing"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

func TestABlockedPositionIsNotFreeAndNeverAssigned(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	if !m.Block(at(1, 1, 2), "POSITION_OCCUPIED") {
		t.Fatal("Block must report a change the first time")
	}
	if m.Block(at(1, 1, 2), "POSITION_OCCUPIED") {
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
	m.Block(at(1, 1, 1), "POSITION_BLOCKED")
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
	p := stored(t, m, "s1", "A", storagemap.Fast)
	m.Block(p, "CONTAINER_NOT_AT_POSITION")
	if got := m.Free(); got != 3 {
		t.Fatalf("Free = %d, want 3 (the blocked position is already occupied)", got)
	}
}

func TestUnblockFreesThePositionAndRefusesAnUnblockedOne(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 2, 1), "POSITION_OCCUPIED")
	if err := m.Unblock(at(1, 2, 1)); err != nil {
		t.Fatal(err)
	}
	if m.Blocked(at(1, 2, 1)) || m.Free() != 4 {
		t.Fatal("an unblocked position is free again")
	}
	if err := m.Unblock(at(1, 2, 1)); !errors.Is(err, storagemap.ErrPositionNotBlocked) {
		t.Fatalf("Unblock of a free position = %v, want ErrPositionNotBlocked", err)
	}
}

func TestBlockRefusesAPositionOutsideTheAisle(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	if m.Block(layout.Position{Aisle: 2, Level: 1, Slot: 1, Depth: 1}, "X") || m.Block(layout.Position{}, "X") {
		t.Fatal("a position outside the aisle cannot be blocked")
	}
}

func TestTheBlockedSetSurvivesASnapshot(t *testing.T) {
	m := storagemap.New(tiny(), 1)
	m.Block(at(1, 2, 2), "POSITION_OCCUPIED")
	s := m.Snapshot()
	if s.Blocked[at(1, 2, 2)] != "POSITION_OCCUPIED" {
		t.Fatalf("Snapshot.Blocked = %v", s.Blocked)
	}
	r, err := storagemap.Rehydrate(tiny(), s)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Blocked(at(1, 2, 2)) || r.Free() != 3 {
		t.Fatal("the rehydrated map lost its blocked position")
	}
	s.Blocked = map[layout.Position]string{{Aisle: 1, Level: 9, Slot: 1, Depth: 1}: "X"}
	if _, err := storagemap.Rehydrate(tiny(), s); !errors.Is(err, storagemap.ErrCorruptSnapshot) {
		t.Fatalf("a blocked position outside the layout = %v, want ErrCorruptSnapshot", err)
	}
	s.Blocked = map[layout.Position]string{at(1, 1, 1): ""}
	if _, err := storagemap.Rehydrate(tiny(), s); !errors.Is(err, storagemap.ErrCorruptSnapshot) {
		t.Fatalf("a blocked position without a reason = %v, want ErrCorruptSnapshot", err)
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
