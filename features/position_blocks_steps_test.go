package features_test

import (
	"fmt"

	"github.com/cucumber/godog"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
)

func registerPositionBlockSteps(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the PLC fails the pending command with "([^"]*)"$`, w.failPending)
	sc.Step(`^the AS/RS has (\d+) position blocks?(?: found by the job of "([^"]*)")?$`, w.positionBlocks)
	sc.Step(`^(\d+) positions are free$`, w.positionsFree)
	sc.Step(`^the operator releases the position block$`, w.releaseBlock)
}

func (w *world) failPending(reason string) error {
	cmd := w.pending()
	if err := w.ackPending(); err != nil {
		return err
	}
	_, err := w.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: cmd.JobID, Reason: reason})
	return err
}

func (w *world) positionBlocks(n int, c string) error {
	bs, err := w.svc.PositionBlocks(w.ctx, w.asrs)
	if err != nil {
		return err
	}
	if len(bs) != n {
		return fmt.Errorf("%d position blocks, want %d", len(bs), n)
	}
	if c != "" && (len(bs) == 0 || bs[0].StorageJobID != w.byBox[c]) {
		return fmt.Errorf("block %+v was not found by the job of %s", bs, c)
	}
	return nil
}

func (w *world) positionsFree(n int) error {
	c, err := w.svc.Capacity(w.ctx, w.asrs)
	if err != nil {
		return err
	}
	if c.PositionsFree != n {
		return fmt.Errorf("%d positions free, want %d", c.PositionsFree, n)
	}
	return nil
}

func (w *world) releaseBlock() error {
	bs, err := w.svc.PositionBlocks(w.ctx, w.asrs)
	if err != nil || len(bs) == 0 {
		return fmt.Errorf("no block to release: %v", err)
	}
	_, err = w.svc.ReleasePositionBlock(w.ctx, w.asrs, bs[0].ID, "operator-7")
	return err
}
