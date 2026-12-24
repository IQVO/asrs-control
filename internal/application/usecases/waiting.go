package usecases

import (
	"context"

	"github.com/IQVO/asrs-control/internal/domain/layout"
)

// observeWaiting publishes, after the outermost unit of work committed, which output ports of
// the aisle are stalled in order behind a PositionBlock (ADR 0007): the waiting_on_block gauge
// is set for every output port of the aisle from the scheduling pass (1 waiting, 0 not), so it
// cannot drift, and the first pass a port starts waiting on a block logs one WARN naming the
// block an operator can release. No position is logged (invariant 6).
func (s *Service) observeWaiting(ctx, base context.Context, a *aisle) {
	if !a.scheduled {
		return
	}
	on := map[string]string{}
	for _, w := range a.waiting {
		on[w.PortID] = w.BlockID
	}
	asrsID, outs := a.l.ID, a.l.OutputPorts(a.m.Aisle())
	s.d.UoW.AfterCommit(ctx, func() {
		for _, p := range outs {
			s.reportWait(base, asrsID, p, on[p.ID])
		}
	})
}

func (s *Service) reportWait(ctx context.Context, asrsID string, p layout.Port, blockID string) {
	if m := s.d.Metrics; m != nil {
		m.PortWaitingOnBlock(ctx, asrsID, p.ID, blockID != "")
	}
	key := asrsID + "/" + p.ID
	s.waitsMu.Lock()
	prev := s.waits[key]
	if blockID == "" {
		delete(s.waits, key)
	} else {
		s.waits[key] = blockID
	}
	s.waitsMu.Unlock()
	if blockID != "" && blockID != prev {
		s.d.Log.WarnContext(ctx, "output port waiting on a position block; release the block or cancel the waiting retrieve",
			"asrs", sanitizeLog(asrsID), "port", sanitizeLog(p.ID), "block", sanitizeLog(blockID))
	}
}
