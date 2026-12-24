package http_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/application/telegrams"
)

// blockOne stores C1 and lets the PLC fail it POSITION_OCCUPIED, which blocks its target.
func blockOne(t *testing.T, a *api) string {
	t.Helper()
	rec := a.do(http.MethodPost, "/asrs/ASRS1/storage-jobs", `{"kind":"STORE","container_id":"C1","port_id":"IN1"}`, "")
	jobID, _ := decode(t, rec)["storage_job_id"].(string)
	ctx := context.Background()
	if err := a.svc.HandleAck(ctx, "ASRS1", a.down.Last("ASRS1").TelegramID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.HandleUp(ctx, "ASRS1", telegrams.UpTelegram{Type: telegrams.UpJobFailed, TelegramID: "up-1", JobID: jobID,
		Reason: "POSITION_OCCUPIED", Timestamp: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	return jobID
}

func TestPositionBlocksAreListedByIDAndJobWithoutAPosition(t *testing.T) {
	a := newAPI(t)
	jobID := blockOne(t, a)
	rec := a.do(http.MethodGet, "/asrs/ASRS1/position-blocks", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	items, _ := decode(t, rec)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", items)
	}
	b := items[0].(map[string]any)
	if b["block_id"] == "" || b["storage_job_id"] != jobID || b["reason"] != "POSITION_OCCUPIED" || b["blocked_at"] != "2026-11-20T08:00:00Z" {
		t.Fatalf("block = %v", b)
	}
	for _, field := range []string{"aisle", "level", "slot", "depth", "position", "position_code"} {
		if _, leaked := b[field]; leaked {
			t.Errorf("the block leaks %q", field)
		}
	}
	if nf := a.do(http.MethodGet, "/asrs/NOPE/position-blocks", "", ""); nf.Code != http.StatusNotFound {
		t.Fatalf("unknown asrs = %d", nf.Code)
	}
}

func TestReleasingABlockIsIdempotentAndThenNotFound(t *testing.T) {
	a := newAPI(t)
	blockOne(t, a)
	items, _ := decode(t, a.do(http.MethodGet, "/asrs/ASRS1/position-blocks", "", ""))["items"].([]any)
	id := items[0].(map[string]any)["block_id"].(string)
	path := "/asrs/ASRS1/position-blocks/" + id + "/releases"
	first := a.do(http.MethodPost, path, `{"released_by":"operator-7"}`, "rel-1")
	if first.Code != http.StatusOK || decode(t, first)["block_id"] != id || decode(t, first)["released_by"] != "operator-7" {
		t.Fatalf("release = %d %s", first.Code, first.Body.String())
	}
	again := a.do(http.MethodPost, path, `{"released_by":"operator-7"}`, "rel-1")
	if again.Code != http.StatusOK || again.Header().Get("Idempotency-Replayed") != "true" || again.Body.String() != first.Body.String() {
		t.Fatalf("replay = %d %s", again.Code, again.Body.String())
	}
	gone := a.do(http.MethodPost, path, "", "rel-2")
	if gone.Code != http.StatusNotFound || decode(t, gone)["code"] != "position-block-not-found" {
		t.Fatalf("second release = %d %s", gone.Code, gone.Body.String())
	}
	if items, _ := decode(t, a.do(http.MethodGet, "/asrs/ASRS1/position-blocks", "", ""))["items"].([]any); len(items) != 0 {
		t.Fatalf("after the release = %v", items)
	}
}

func TestReleasedByIsBoundedLikeAnID(t *testing.T) {
	a := newAPI(t)
	blockOne(t, a)
	items, _ := decode(t, a.do(http.MethodGet, "/asrs/ASRS1/position-blocks", "", ""))["items"].([]any)
	path := "/asrs/ASRS1/position-blocks/" + items[0].(map[string]any)["block_id"].(string) + "/releases"
	for name, body := range map[string]string{
		"129 runes":      `{"released_by":"` + strings.Repeat("é", 129) + `"}`,
		"a control char": `{"released_by":"op\u0007"}`,
	} {
		if rec := a.do(http.MethodPost, path, body, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: release = %d %s, want 400", name, rec.Code, rec.Body.String())
		}
	}
	if rec := a.do(http.MethodPost, path, `{"released_by":"`+strings.Repeat("é", 128)+`"}`, ""); rec.Code != http.StatusOK {
		t.Fatalf("128 runes: release = %d %s, want 200", rec.Code, rec.Body.String())
	}
}

func TestAReleaseKeyReusedWithAnotherBodyIs409(t *testing.T) {
	a := newAPI(t)
	blockOne(t, a)
	items, _ := decode(t, a.do(http.MethodGet, "/asrs/ASRS1/position-blocks", "", ""))["items"].([]any)
	path := "/asrs/ASRS1/position-blocks/" + items[0].(map[string]any)["block_id"].(string) + "/releases"
	if rec := a.do(http.MethodPost, path, `{"released_by":"op-1"}`, "k"); rec.Code != http.StatusOK {
		t.Fatalf("release = %d", rec.Code)
	}
	if rec := a.do(http.MethodPost, path, `{"released_by":"op-2"}`, "k"); rec.Code != http.StatusConflict || decode(t, rec)["code"] != "idempotency-key-reused" {
		t.Fatalf("reuse = %d %s, want 409 idempotency-key-reused", rec.Code, rec.Body.String())
	}
}
