package usecases

import (
	"context"

	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
)

// plcReasonJobDone is the block reason when the map refused to apply a JOB_DONE: the PLC sent no
// reason code of its own.
const plcReasonJobDone = "JOB_DONE_NOT_APPLICABLE"

// blockMismatch takes the position a storage map mismatch is about out of use (ADR 0007): a
// store's target, a retrieve's or a reshuffle's source. It is part of the aisle's write, so the
// changed free count goes out on the same unit of work's AsrsCapacityChanged.
func (a *aisle) blockMismatch(ctx context.Context, j *storagejob.Job, plcReason string) {
	var p layout.Position
	if j.Kind() == storagejob.Store {
		p = j.To()
	} else {
		p = j.From()
	}
	if a.m.Block(p, plcReason) {
		a.s.d.Log.WarnContext(ctx, "rack position blocked after a storage map mismatch", "asrs", sanitizeLog(a.l.ID),
			"aisle", a.m.Aisle(), "job", j.ID(), "plcReason", sanitizeLog(plcReason))
	}
}

// displaced records a retrieve that presented over a container whose pickup was never confirmed.
func (a *aisle) displaced(ctx context.Context, j *storagejob.Job, prev string) {
	a.s.d.Log.WarnContext(ctx, "presented over a container whose pickup was never confirmed", "port", sanitizeLog(j.PortID()),
		"replaced", sanitizeLog(prev))
	a.events = append(a.events, storagejob.ContainerDisplacedAtPort{AsrsID: a.l.ID, PortID: j.PortID(),
		DisplacedContainerID: prev, ByJobID: j.ID(), ByContainerID: j.ContainerID(), At: a.now})
}
