package usecases

import (
	"context"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// plcReasonJobDone is the block reason when the map refused to apply a JOB_DONE: the PLC sent no
// reason code of its own.
const plcReasonJobDone = "JOB_DONE_NOT_APPLICABLE"

// blockMismatch takes the position a storage map mismatch is about out of use (ADR 0007): a
// store's target, a retrieve's or a reshuffle's source. The PositionBlock gets an opaque id and
// is raised as StoragePositionBlocked in the aisle's unit of work, whose AsrsCapacityChanged
// carries the changed free count. No position leaves the context (AS-R1).
func (a *aisle) blockMismatch(ctx context.Context, j *storagejob.Job, plcReason string) {
	var p layout.Position
	if j.Kind() == storagejob.Store {
		p = j.To()
	} else {
		p = j.From()
	}
	b := storagemap.Block{ID: a.s.d.IDs.NewID(), StorageJobID: j.ID(), Reason: plcReason, BlockedAt: a.now}
	if !a.m.Block(p, b) {
		return
	}
	a.s.d.Log.WarnContext(ctx, "rack position blocked after a storage map mismatch", "asrs", sanitizeLog(a.l.ID),
		"aisle", a.m.Aisle(), "block", b.ID, "job", j.ID(), "plcReason", sanitizeLog(plcReason))
	a.events = append(a.events, storagemap.StoragePositionBlocked{AsrsID: a.l.ID, BlockID: b.ID,
		StorageJobID: b.StorageJobID, Reason: b.Reason, At: a.now})
}

// displaced records a retrieve that presented over a container whose pickup was never confirmed.
func (a *aisle) displaced(ctx context.Context, j *storagejob.Job, prev string) {
	a.s.d.Log.WarnContext(ctx, "presented over a container whose pickup was never confirmed", "port", sanitizeLog(j.PortID()),
		"replaced", sanitizeLog(prev))
	a.events = append(a.events, storagejob.ContainerDisplacedAtPort{AsrsID: a.l.ID, PortID: j.PortID(),
		DisplacedContainerID: prev, ByJobID: j.ID(), ByContainerID: j.ContainerID(), At: a.now})
}

// PositionBlocks lists every PositionBlock of the AS/RS, aisle by aisle, oldest first. No
// position is returned (invariant 6).
func (s *Service) PositionBlocks(ctx context.Context, asrsID string) ([]storagemap.Block, error) {
	l, err := s.Layout(asrsID)
	if err != nil {
		return nil, err
	}
	var out []storagemap.Block
	for n := 1; n <= l.Aisles; n++ {
		m, err := s.d.Maps.Get(ctx, l, n)
		if err != nil {
			return nil, err
		}
		out = append(out, m.Blocks()...)
	}
	return out, nil
}

// ReleasePositionBlock puts a blocked position back into use (the operator found the rack and
// the map agree again) and raises StoragePositionUnblocked in the same unit of work.
func (s *Service) ReleasePositionBlock(ctx context.Context, asrsID, blockID, by string) (storagemap.Block, error) {
	l, err := s.Layout(asrsID)
	if err != nil {
		return storagemap.Block{}, err
	}
	n, err := s.aisleOfBlock(ctx, l, blockID)
	if err != nil {
		return storagemap.Block{}, err
	}
	var released storagemap.Block
	err = s.inAisle(ctx, l, n, func(ctx context.Context, a *aisle) error {
		b, err := a.m.Release(blockID)
		if err != nil {
			return ErrBlockNotFound
		}
		released = b
		a.events = append(a.events, storagemap.StoragePositionUnblocked{AsrsID: l.ID, BlockID: b.ID, By: by, At: a.now})
		return nil
	})
	return released, err
}

func (s *Service) aisleOfBlock(ctx context.Context, l layout.Layout, blockID string) (int, error) {
	for n := 1; n <= l.Aisles; n++ {
		m, err := s.d.Maps.Get(ctx, l, n)
		if err != nil {
			return 0, err
		}
		if m.HasBlock(blockID) {
			return n, nil
		}
	}
	return 0, ErrBlockNotFound
}
