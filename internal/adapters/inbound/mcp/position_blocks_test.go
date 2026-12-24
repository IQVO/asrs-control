package mcp_test

import (
	"context"
	"strings"
	"testing"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
	"github.com/IQVO/asrs-control/internal/application/usecases"
)

func TestListPositionBlocksNamesTheBlockAndItsJobButNoPosition(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	j, err := h.svc.RequestStore(ctx, usecases.StoreRequest{AsrsID: "ASRS1", ContainerID: "C1", PortID: "IN1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.HandleAck(ctx, "ASRS1", h.down.Last("ASRS1").TelegramID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.HandleUp(ctx, "ASRS1", telegrams.UpTelegram{Type: telegrams.UpJobFailed, TelegramID: "up-1", JobID: j.ID(),
		Reason: "POSITION_OCCUPIED", Timestamp: t0}); err != nil {
		t.Fatal(err)
	}
	res := h.call("list_position_blocks", `{"asrsId":"ASRS1"}`)
	var out struct {
		Items []map[string]any `json:"items"`
	}
	h.structured(res, &out)
	if len(out.Items) != 1 || out.Items[0]["block_id"] == "" || out.Items[0]["storage_job_id"] != j.ID() ||
		out.Items[0]["reason"] != "POSITION_OCCUPIED" || out.Items[0]["blocked_at"] != "2026-11-20T08:00:00Z" {
		t.Fatalf("items = %+v", out.Items)
	}
	for _, field := range []string{"aisle", "level", "slot", "depth", "position"} {
		if _, leaked := out.Items[0][field]; leaked {
			t.Errorf("the block leaks %q", field)
		}
	}
	if got := errorText(h.call("list_position_blocks", `{"asrsId":"NOPE"}`)); !strings.Contains(got, "asrs-not-found") {
		t.Fatalf("unknown asrs = %q", got)
	}
}
