package storagemap

import "time"

// StoragePositionBlocked: a storage map mismatch took a rack position out of use (ADR 0007,
// ruling AS-R1). It carries the opaque block id and the storage job that found the mismatch,
// never the position (invariant 6).
type StoragePositionBlocked struct {
	AsrsID, BlockID, StorageJobID, Reason string
	At                                    time.Time
}

// StoragePositionUnblocked: an operator released a PositionBlock; the position is in use again.
// By is who released it ("" when the caller did not say).
type StoragePositionUnblocked struct {
	AsrsID, BlockID, By string
	At                  time.Time
}
