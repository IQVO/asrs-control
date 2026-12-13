package storagemap

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/IQVO/asrs-control/internal/domain/layout"
)

// ErrBlockNotFound: Release of a block id the aisle does not hold. (ErrNotBlocked is a different
// thing: a back position with no container in front of it.)
var ErrBlockNotFound = errors.New("storagemap: no such position block")

// Block is a PositionBlock (ADR 0007): a rack position taken out of use after the
// PLC and the map disagreed about it. It is addressed by its own opaque ID and the storage job
// that found the mismatch; its position never leaves the context (invariant 6).
type Block struct {
	ID, StorageJobID, Reason string
	BlockedAt                time.Time
}

func (b Block) complete() bool { return b.ID != "" && b.StorageJobID != "" && b.Reason != "" }

// Block takes p out of use: it is never assigned, it no longer counts as free, and a retrieve
// from it fails instead of re-dispatching. The map's record of p (a container, if any) is kept as
// it is. It reports whether p was newly blocked; a position outside the aisle, an already blocked
// one, or an incomplete block, blocks nothing.
func (m *Map) Block(p layout.Position, b Block) bool {
	if !m.inAisle(p) || !b.complete() || m.blocked[p].ID != "" || m.HasBlock(b.ID) {
		return false
	}
	m.blocked[p] = b
	return true
}

// Release puts the position of block id back into use and returns the block.
func (m *Map) Release(id string) (Block, error) {
	for p, b := range m.blocked {
		if b.ID == id {
			delete(m.blocked, p)
			return b, nil
		}
	}
	return Block{}, ErrBlockNotFound
}

// HasBlock reports whether the aisle holds block id.
func (m *Map) HasBlock(id string) bool {
	for _, b := range m.blocked {
		if b.ID == id {
			return true
		}
	}
	return false
}

// Blocks is every block of the aisle, oldest first (then by id). No position is returned.
func (m *Map) Blocks() []Block {
	out := make([]Block, 0, len(m.blocked))
	for _, b := range m.blocked {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b Block) int {
		return cmp.Or(a.BlockedAt.Compare(b.BlockedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// Blocked reports whether p is out of use after a mismatch.
func (m *Map) Blocked(p layout.Position) bool { return m.blocked[p].ID != "" }

// Unreachable reports whether a retrieve from p cannot run: p, or the front it is reached
// through, is blocked.
func (m *Map) Unreachable(p layout.Position) bool {
	return m.Blocked(p) || (p.Depth == 2 && m.Blocked(p.Front()))
}

// blockedEmpty counts the positions a block takes out of the free count that are not already
// counted as occupied or reserved: every empty blocked position, and an empty back behind a
// blocked front (it is never assigned, D1).
func (m *Map) blockedEmpty() int {
	n := 0
	for p := range m.blocked {
		if m.Empty(p) {
			n++
		}
		if back := p.Back(); p.Depth == 1 && m.l.DoubleDeep && m.Empty(back) && !m.Blocked(back) {
			n++
		}
	}
	return n
}

func (m *Map) restoreBlocked(s Snapshot) error {
	for p, b := range s.Blocked {
		if !m.inAisle(p) || !b.complete() || m.HasBlock(b.ID) {
			return fmt.Errorf("%w: block %q at %s", ErrCorruptSnapshot, b.ID, p)
		}
		m.blocked[p] = b
	}
	return nil
}

// Empty reports whether the map has p neither occupied nor reserved.
func (m *Map) Empty(p layout.Position) bool { return m.slots[p] == "" && m.reserved[p] == "" }

// BlockAt is the block that took p out of use, if any.
func (m *Map) BlockAt(p layout.Position) (Block, bool) {
	b := m.blocked[p]
	return b, b.ID != ""
}
