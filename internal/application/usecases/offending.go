package usecases

import (
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// The PLC reason codes a storage map mismatch is reported with (telegram protocol v1, ADR 0002).
const (
	plcPositionOccupied       = "POSITION_OCCUPIED"         // the target holds a container
	plcContainerNotAtPosition = "CONTAINER_NOT_AT_POSITION" // the source does not hold the container
	plcPositionBlocked        = "POSITION_BLOCKED"          // the front a back position is reached through is occupied
)

// offendingPosition is the position a mismatch is about, from the job kind and the PLC reason
// (the PLC's precheck order, ADR 0007 decision 1): POSITION_OCCUPIED is about the target,
// CONTAINER_NOT_AT_POSITION about the source, POSITION_BLOCKED about the front of the target
// (store) or the source (retrieve); for a move, the front of the source or target the map has
// empty, since that is the one the PLC and the map disagree about (the target when neither is a
// back). A JOB_DONE the map cannot apply is about a store's target, else the source.
func offendingPosition(m *storagemap.Map, kind storagejob.Kind, plcReason string, from, to layout.Position) layout.Position {
	switch {
	case plcReason == plcPositionOccupied && kind != storagejob.Retrieve:
		return to
	case plcReason == plcContainerNotAtPosition && kind != storagejob.Store:
		return from
	case plcReason == plcPositionBlocked && kind == storagejob.Store:
		return to.Front()
	case plcReason == plcPositionBlocked && kind == storagejob.Retrieve:
		return from.Front()
	case plcReason == plcPositionBlocked:
		for _, p := range []layout.Position{from, to} {
			if p.Depth == 2 && m.Empty(p.Front()) {
				return p.Front()
			}
		}
		return to
	case kind == storagejob.Store:
		return to
	default:
		return from
	}
}
