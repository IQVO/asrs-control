package layout

import (
	"errors"
	"strconv"
	"testing"

	"pgregory.net/rapid"
)

func genPropLayout() *rapid.Generator[Layout] {
	return rapid.Custom(func(t *rapid.T) Layout {
		aisles := rapid.IntRange(1, 4).Draw(t, "aisles")
		l := Layout{ID: "ASRS1", Aisles: aisles, Levels: rapid.IntRange(1, 5).Draw(t, "levels"), Slots: rapid.IntRange(1, 6).Draw(t, "slots"),
			DoubleDeep: rapid.Bool().Draw(t, "doubleDeep"),
			Cost:       Cost{PerLevel: rapid.Float64Range(0, 10).Draw(t, "perLevel"), PerSlot: rapid.Float64Range(0, 10).Draw(t, "perSlot")}}
		for a := 1; a <= aisles; a++ {
			l.Ports = append(l.Ports, Port{ID: "IN" + strconv.Itoa(a), Aisle: a, Kind: PortInput}, Port{ID: "OUT" + strconv.Itoa(a), Aisle: a, Kind: PortOutput})
		}
		return l
	})
}

// TestLayoutGeometryProp: for any valid layout, AislePositions lists exactly PositionsPerAisle distinct positions,
// all of that aisle, all Contained, front before back, and TotalPositions is aisles times that; a position just
// outside any bound is not Contained.
func TestLayoutGeometryProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l := genPropLayout().Draw(t, "layout")
		if err := l.Validate(); err != nil {
			t.Fatalf("generated layout is valid but Validate says %v", err)
		}
		aisle := rapid.IntRange(1, l.Aisles).Draw(t, "aisle")
		ps := l.AislePositions(aisle)
		if len(ps) != l.PositionsPerAisle() || l.TotalPositions() != l.Aisles*l.PositionsPerAisle() {
			t.Fatalf("%d positions, PositionsPerAisle %d, Total %d", len(ps), l.PositionsPerAisle(), l.TotalPositions())
		}
		seen := map[Position]bool{}
		for _, p := range ps {
			if seen[p] || p.Aisle != aisle || !l.Contains(p) || p.IsZero() {
				t.Fatalf("position %s: duplicate=%v, aisle %d, contained=%v", p, seen[p], aisle, l.Contains(p))
			}
			seen[p] = true
			if p.Front().Depth != 1 || p.Back().Depth != 2 || p.Front().Level != p.Level {
				t.Fatalf("Front/Back of %s are %s / %s", p, p.Front(), p.Back())
			}
		}
		p := ps[rapid.IntRange(0, len(ps)-1).Draw(t, "i")]
		for _, out := range []Position{
			{p.Aisle + l.Aisles, p.Level, p.Slot, p.Depth}, {p.Aisle, l.Levels + 1, p.Slot, p.Depth}, {p.Aisle, p.Level, l.Slots + 1, p.Depth},
			{p.Aisle, p.Level, p.Slot, l.MaxDepth() + 1}, {p.Aisle, 0, p.Slot, p.Depth}, {p.Aisle, p.Level, p.Slot, 0}, {0, p.Level, p.Slot, p.Depth},
		} {
			if l.Contains(out) {
				t.Fatalf("%s is outside the layout (%d aisles %d levels %d slots depth %d) but Contained", out, l.Aisles, l.Levels, l.Slots, l.MaxDepth())
			}
		}
	})
}

// TestLayoutCostIsMonotonicProp: travel cost never decreases with the level or the slot (weights are non-negative).
func TestLayoutCostIsMonotonicProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l := genPropLayout().Draw(t, "layout")
		p := Position{Aisle: 1, Level: rapid.IntRange(1, l.Levels).Draw(t, "level"), Slot: rapid.IntRange(1, l.Slots).Draw(t, "slot"), Depth: 1}
		up, right := p, p
		up.Level++
		right.Slot++
		if l.CostOf(up) < l.CostOf(p) || l.CostOf(right) < l.CostOf(p) {
			t.Fatalf("cost of %s=%v, one level up %v, one slot over %v", p, l.CostOf(p), l.CostOf(up), l.CostOf(right))
		}
	})
}

// TestUnitIDRoundTripProp: AisleOfUnit(UnitID(a)) == a for every aisle of the layout; one past the last aisle is refused.
func TestUnitIDRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l := genPropLayout().Draw(t, "layout")
		a := rapid.IntRange(1, l.Aisles).Draw(t, "aisle")
		if got, ok := l.AisleOfUnit(l.UnitID(a)); !ok || got != a {
			t.Fatalf("AisleOfUnit(%q) = %d,%v, want %d", l.UnitID(a), got, ok, a)
		}
		if _, ok := l.AisleOfUnit(l.UnitID(l.Aisles + 1)); ok {
			t.Fatalf("unit %s is beyond the %d aisles", l.UnitID(l.Aisles+1), l.Aisles)
		}
		if _, ok := l.AisleOfUnit(l.UnitID(0)); ok {
			t.Fatal("unit A0 is not an aisle")
		}
	})
}

// TestValidateRefusesBrokenLayoutsProp: breaking any one rule of a valid layout is refused with ErrInvalidLayout.
func TestValidateRefusesBrokenLayoutsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		l := genPropLayout().Draw(t, "layout")
		switch rapid.IntRange(0, 6).Draw(t, "break") {
		case 0:
			l.ID = rapid.SampledFrom([]string{"", "has space", "a/b", "this-id-is-far-too-long-to-be-an-mqtt-topic-segment"}).Draw(t, "badID")
		case 1:
			l.Aisles = 0
		case 2:
			l.Levels = -1
		case 3:
			l.Cost.PerSlot = -0.5
		case 4:
			l.Ports = l.Ports[:len(l.Ports)-1] // the last aisle loses its OUTPUT port
		case 5:
			l.Ports = append(l.Ports, l.Ports[0]) // a port declared twice
		default:
			l.Ports[0].Kind = "SIDEWAYS"
		}
		if err := l.Validate(); !errors.Is(err, ErrInvalidLayout) {
			t.Fatalf("broken layout %+v: got %v, want ErrInvalidLayout", l, err)
		}
	})
}

// FuzzAisleOfUnitNeverPanics: any telegram unit id either parses to an aisle of the layout or is refused, and the
// canonical id of the parsed aisle parses back to the same aisle.
func FuzzAisleOfUnitNeverPanics(f *testing.F) {
	for _, s := range []string{"A1", "A0", "A", "", "a1", "A-1", "A+2", "A01", "A99999999999999999999", "A2147483648", "A 1", "B1"} {
		f.Add(s, 3)
	}
	f.Fuzz(func(t *testing.T, unit string, aisles int) {
		l := Layout{Aisles: aisles}
		a, ok := l.AisleOfUnit(unit)
		if !ok {
			return
		}
		if a < 1 || a > aisles {
			t.Fatalf("AisleOfUnit(%q) = %d outside 1..%d", unit, a, aisles)
		}
		if back, ok := l.AisleOfUnit(l.UnitID(a)); !ok || back != a {
			t.Fatalf("UnitID(%d) = %q does not parse back (%d,%v)", a, l.UnitID(a), back, ok)
		}
	})
}

// FuzzLayoutValidateNeverPanics: any layout, however broken, is validated without panicking; an accepted one has
// positive dimensions and bounded ids.
func FuzzLayoutValidateNeverPanics(f *testing.F) {
	f.Add("ASRS1", 1, 1, 1, "IN1", "OUT1", 1, "INPUT")
	f.Add("", 0, 0, 0, "", "", 0, "")
	f.Fuzz(func(t *testing.T, id string, aisles, levels, slots int, in, out string, portAisle int, kind string) {
		l := Layout{ID: id, Aisles: aisles, Levels: levels, Slots: slots,
			Ports: []Port{{ID: in, Aisle: portAisle, Kind: PortKind(kind)}, {ID: out, Aisle: portAisle, Kind: PortOutput}}}
		if err := l.Validate(); err != nil {
			if !errors.Is(err, ErrInvalidLayout) {
				t.Fatalf("Validate returned %v, not wrapping ErrInvalidLayout", err)
			}
			return
		}
		if l.Aisles < 1 || l.Levels < 1 || l.Slots < 1 || !idPattern.MatchString(l.ID) {
			t.Fatalf("Validate accepted %+v", l)
		}
	})
}
