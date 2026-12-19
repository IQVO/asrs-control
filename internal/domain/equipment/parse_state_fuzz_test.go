package equipment_test

import (
	"errors"
	"testing"

	"github.com/IQVO/asrs-control/internal/domain/equipment"
)

// FuzzParseState: any string is parsed without panicking; only IDLE, EXECUTE and HELD are accepted (protocol v1) and
// everything else wraps ErrUnknownState.
func FuzzParseState(f *testing.F) {
	for _, s := range []string{"IDLE", "EXECUTE", "HELD", "SUSPENDED", "STOPPED", "ABORTED", "", "idle", "IDLE "} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		st, err := equipment.ParseState(s)
		if err != nil {
			if !errors.Is(err, equipment.ErrUnknownState) || st != "" {
				t.Fatalf("ParseState(%q) = %q, %v", s, st, err)
			}
			return
		}
		if string(st) != s || (st != equipment.Idle && st != equipment.Execute && st != equipment.Held) {
			t.Fatalf("ParseState(%q) = %q", s, st)
		}
	})
}
