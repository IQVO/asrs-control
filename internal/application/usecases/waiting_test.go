package usecases_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
)

// waitBehindABlock leaves a retrieve of A queued behind a blocked front and returns it with the block id.
func waitBehindABlock(t *testing.T, h *harness) (*storagejob.Job, string) {
	t.Helper()
	h.stored("A", "IN1") // a back
	r := h.retrieve("A")
	h.ackLast()
	h.up(telegrams.UpTelegram{Type: telegrams.UpJobFailed, JobID: r.ID(), Reason: "POSITION_BLOCKED"})
	again := h.retrieve("A")
	if got := h.job(again.ID()); got.Status() != storagejob.Queued {
		t.Fatalf("the retrieve behind the blocked front = %s, want QUEUED", got.Status())
	}
	return again, eventsOf[storagemap.StoragePositionBlocked](h)[0].BlockID
}

func TestAPortWaitingOnABlockRaisesTheGaugeAndClearsItOnRelease(t *testing.T) {
	m := &fakeMetrics{}
	h := newHarnessWith(t, tinyLayout(), m)
	_, id := waitBehindABlock(t, h)
	if w, _ := m.waitingOn("OUT1"); !w {
		t.Fatal("waiting_on_block{OUT1} is not raised while the retrieve waits")
	}
	h.store("B", "IN1") // another pass of the aisle keeps it raised (recomputed, not counted)
	if w, _ := m.waitingOn("OUT1"); !w {
		t.Fatal("waiting_on_block{OUT1} dropped on an unrelated pass")
	}
	if _, err := h.svc.ReleasePositionBlock(h.ctx, "ASRS1", id, ""); err != nil {
		t.Fatal(err)
	}
	if w, set := m.waitingOn("OUT1"); w || !set {
		t.Fatalf("waiting_on_block{OUT1} after the release = %v (set %v), want 0", w, set)
	}
}

func TestCancellingTheWaitingRetrieveClearsTheGauge(t *testing.T) {
	m := &fakeMetrics{}
	h := newHarnessWith(t, tinyLayout(), m)
	r, _ := waitBehindABlock(t, h)
	if _, err := h.svc.Cancel(h.ctx, "ASRS1", r.ID()); err != nil {
		t.Fatal(err)
	}
	if w, set := m.waitingOn("OUT1"); w || !set {
		t.Fatalf("waiting_on_block{OUT1} after the cancel = %v (set %v), want 0", w, set)
	}
}

func TestThePortStartingToWaitOnABlockIsLoggedOnceWithTheBlockID(t *testing.T) {
	var buf bytes.Buffer
	h := newHarnessLogged(t, tinyLayout(), slog.New(slog.NewTextHandler(&buf, nil)))
	_, id := waitBehindABlock(t, h)
	h.store("B", "IN1")
	lines := []string{}
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, "waiting on a position block") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("WARN lines = %q, want exactly one", lines)
	}
	l := lines[0]
	if !strings.Contains(l, "level=WARN") || !strings.Contains(l, "asrs=ASRS1") || !strings.Contains(l, "port=OUT1") ||
		!strings.Contains(l, "block="+id) {
		t.Fatalf("WARN = %q, want asrs, port and block id", l)
	}
	for _, leak := range []string{"A1-L", "level=1 ", "slot=", "depth="} {
		if strings.Contains(l, leak) {
			t.Errorf("the WARN leaks a coordinate (%q): %q", leak, l)
		}
	}
}
