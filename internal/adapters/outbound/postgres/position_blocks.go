package postgres

import (
	"sort"
	"time"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// blockJSON is one PositionBlock inside the storage map snapshot (ADR 0007, AS-R1). It lives in
// the aisle's map row, not a table of its own: the block and the position it takes out of use
// change together under the same row lock, so no second source of truth can drift. A row written
// before blocks existed decodes to none.
type blockJSON struct {
	Aisle        int       `json:"a"`
	Level        int       `json:"l"`
	Slot         int       `json:"s"`
	Depth        int       `json:"d"`
	ID           string    `json:"id"`
	StorageJobID string    `json:"job"`
	Reason       string    `json:"reason"`
	BlockedAt    time.Time `json:"at"`
}

func blocks(m map[layout.Position]storagemap.Block) []blockJSON {
	out := make([]blockJSON, 0, len(m))
	for p, b := range m {
		out = append(out, blockJSON{Aisle: p.Aisle, Level: p.Level, Slot: p.Slot, Depth: p.Depth, ID: b.ID,
			StorageJobID: b.StorageJobID, Reason: b.Reason, BlockedAt: b.BlockedAt.UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func unblocks(in []blockJSON) map[layout.Position]storagemap.Block {
	out := map[layout.Position]storagemap.Block{}
	for _, b := range in {
		out[layout.Position{Aisle: b.Aisle, Level: b.Level, Slot: b.Slot, Depth: b.Depth}] = storagemap.Block{ID: b.ID,
			StorageJobID: b.StorageJobID, Reason: b.Reason, BlockedAt: b.BlockedAt}
	}
	return out
}
