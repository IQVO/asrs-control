package storagemap

import (
	"errors"
	"fmt"

	"github.com/IQVO/asrs-control/internal/domain/layout"
)

// ErrPositionNotBlocked: Unblock of a position no mismatch took out of use. (ErrNotBlocked is a
// different thing: a back position with no container in front of it.)
var ErrPositionNotBlocked = errors.New("storagemap: position is not blocked by a storage map mismatch")

// Block takes p out of use after the PLC and the map disagreed about it (ADR 0007): it is never
// assigned, it no longer counts as free, and a retrieve from it fails instead of re-dispatching.
// The map's record of p (a container, if any) is kept as it is. It reports whether p was newly
// blocked; a position outside the aisle, or an empty reason, blocks nothing.
func (m *Map) Block(p layout.Position, reason string) bool {
	if !m.inAisle(p) || reason == "" || m.blocked[p] != "" {
		return false
	}
	m.blocked[p] = reason
	return true
}

// Unblock puts a blocked position back into use.
func (m *Map) Unblock(p layout.Position) error {
	if m.blocked[p] == "" {
		return ErrPositionNotBlocked
	}
	delete(m.blocked, p)
	return nil
}

// Blocked reports whether p is out of use after a mismatch.
func (m *Map) Blocked(p layout.Position) bool { return m.blocked[p] != "" }

// BlockedCount is the number of blocked positions of the aisle.
func (m *Map) BlockedCount() int { return len(m.blocked) }

// Unreachable reports whether a retrieve from p cannot run: p, or the front it is reached
// through, is blocked.
func (m *Map) Unreachable(p layout.Position) bool {
	return m.blocked[p] != "" || (p.Depth == 2 && m.blocked[p.Front()] != "")
}

// blockedEmpty counts the blocked positions not already counted as occupied or reserved.
func (m *Map) blockedEmpty() int {
	n := 0
	for p := range m.blocked {
		if m.slots[p] == "" && m.reserved[p] == "" {
			n++
		}
	}
	return n
}

func (m *Map) restoreBlocked(s Snapshot) error {
	for p, r := range s.Blocked {
		if !m.inAisle(p) || r == "" {
			return fmt.Errorf("%w: blocked position %s", ErrCorruptSnapshot, p)
		}
		m.blocked[p] = r
	}
	return nil
}
