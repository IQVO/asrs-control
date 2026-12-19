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

// TestReasonForPLCIsTotalProp: every PLC reason code maps to a known job reason (an unknown code is an
// equipment fault, never an empty or invented reason), and the three position-mismatch codes map
// to STORAGE_MAP_MISMATCH.
func TestReasonForPLCIsTotalProp(t *testing.T) {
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

// TestRehydrateStateRoundTripsProp: a job rebuilt from its State is the same job, and AssignSeq only
// counts the first time.
func TestRehydrateStateRoundTripsProp(t *testing.T) {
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

// TestJobConstructorsRefuseInvalidSpecsProp: every constructor refuses a spec without its required
// ids / acceptance time with ErrInvalidJob, and accepts the valid one.
func TestJobConstructorsRefuseInvalidSpecsProp(t *testing.T) {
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
