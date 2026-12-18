package mcp

import (
	"strconv"
	"testing"
)

// FuzzParseCursor: any cursor either parses to a positive sequence number whose canonical decimal form parses back to
// the same number, or is refused as invalid-parameter; the empty cursor is the newest page (0). It never panics.
func FuzzParseCursor(f *testing.F) {
	for _, s := range []string{"", "0", "1", "-1", "+5", "007", "9223372036854775807", "9223372036854775808", "1e3", " 1", "0x10", "٣"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		n, err := parseCursor(raw)
		if err != nil {
			if raw == "" {
				t.Fatalf("the empty cursor is the newest page, got %v", err)
			}
			return
		}
		if raw == "" {
			if n != 0 {
				t.Fatalf("empty cursor parsed to %d", n)
			}
			return
		}
		if n <= 0 {
			t.Fatalf("cursor %q parsed to %d, want a positive sequence number", raw, n)
		}
		if back, err := parseCursor(strconv.FormatInt(n, 10)); err != nil || back != n {
			t.Fatalf("cursor %q = %d does not round-trip through its canonical form: %d, %v", raw, n, back, err)
		}
	})
}
