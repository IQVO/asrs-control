package capacity

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

func genSnapshot() *rapid.Generator[Snapshot] {
	return rapid.Custom(func(t *rapid.T) Snapshot {
		total := rapid.IntRange(0, 4).Draw(t, "unitsTotal")
		posTotal := rapid.IntRange(0, 50).Draw(t, "positionsTotal")
		return Snapshot{AsrsID: "ASRS1", UnitsTotal: total, UnitsAvailable: rapid.IntRange(0, total).Draw(t, "unitsAvailable"),
			PositionsTotal: posTotal, PositionsFree: rapid.IntRange(0, posTotal).Draw(t, "positionsFree"), OpenJobs: rapid.IntRange(0, 5).Draw(t, "openJobs")}
	})
}

// TestChangedPublishesExactlyOnChangeProp: a capacity fact is published when the snapshot is not known yet or differs
// from the previous one, never when it is identical, and what is published is the new snapshot at the given instant.
func TestChangedPublishesExactlyOnChangeProp(t *testing.T) {
	at := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	rapid.Check(t, func(t *rapid.T) {
		prev := genSnapshot().Draw(t, "prev")
		next := prev
		if rapid.Bool().Draw(t, "different") {
			next = genSnapshot().Draw(t, "next")
		}
		known := rapid.Bool().Draw(t, "known")
		ev, ok := Changed(prev, known, next, at)
		if want := !known || prev != next; ok != want {
			t.Fatalf("Changed(known=%v, same=%v) = %v, want %v", known, prev == next, ok, want)
		}
		if ok && (ev.Snapshot != next || !ev.At.Equal(at)) {
			t.Fatalf("published %+v, want snapshot %+v at %v", ev, next, at)
		}
		if _, again := Changed(next, true, next, at); again {
			t.Fatal("an unchanged snapshot is never published twice")
		}
	})
}
