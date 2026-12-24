package usecases_test

import (
	"fmt"
	"testing"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/application/usecases"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
)

func propRoomyLayout() layout.Layout {
	l := tinyLayout()
	l.Levels, l.Slots, l.DoubleDeep = 3, 6, false // 18 positions: every pending store holds its own
	return l
}

// TestListJobsPagingProp: walking the keyset cursor (NextBeforeSeq) with any page size and any status filter visits every
// matching external job exactly once, newest first, with full pages until the last one; the cursor is the last job's
// sequence number and is 0 exactly on the last page.
func TestListJobsPagingProp(t *testing.T) {
	outer := t
	rapid.Check(t, func(t *rapid.T) {
		h := newHarness(outer, propRoomyLayout())
		n := rapid.IntRange(0, 18).Draw(t, "jobs")
		var all []string // newest first
		for i := 0; i < n; i++ {
			j := h.store(fmt.Sprintf("C%d", i), "IN1")
			all = append([]string{j.ID()}, all...)
		}
		status := rapid.SampledFrom([]storagejob.Status{"", storagejob.Queued, storagejob.Dispatched, storagejob.Done}).Draw(t, "status")
		var want []string
		for _, id := range all {
			if status == "" || h.job(id).Status() == status {
				want = append(want, id)
			}
		}
		limit := rapid.IntRange(0, usecases.MaxJobPageLimit).Draw(t, "limit")
		got := walkPages(t, h, status, limit, len(want))
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("paged %v, want %v (status %q, limit %d)", got, want, status, limit)
		}
	})
}

// walkPages follows NextBeforeSeq from the newest page to the last and returns the ids it saw.
func walkPages(t *rapid.T, h *harness, status storagejob.Status, limit, matching int) []string {
	size := limit
	if size == 0 {
		size = usecases.DefaultJobPageLimit
	}
	var got []string
	var cursor int64
	for pages := 0; ; pages++ {
		if pages > matching+1 {
			t.Fatalf("paging does not terminate after %d pages over %d jobs", pages, matching)
		}
		page, err := h.svc.ListJobs(h.ctx, usecases.ListJobsRequest{AsrsID: "ASRS1", Status: status, BeforeSeq: cursor, Limit: limit})
		if err != nil {
			t.Fatalf("ListJobs(before %d, limit %d): %v", cursor, limit, err)
		}
		if len(page.Jobs) > size {
			t.Fatalf("page of %d jobs for limit %d", len(page.Jobs), size)
		}
		for _, j := range page.Jobs {
			got = append(got, j.ID())
		}
		if page.NextBeforeSeq == 0 {
			return got
		}
		if len(got) >= matching {
			t.Fatalf("cursor %d offered after the last of %d matching jobs", page.NextBeforeSeq, matching)
		}
		if len(page.Jobs) != size || page.NextBeforeSeq != page.Jobs[len(page.Jobs)-1].Seq() {
			t.Fatalf("cursor %d after a page of %d (size %d), last seq %d", page.NextBeforeSeq, len(page.Jobs), size, page.Jobs[len(page.Jobs)-1].Seq())
		}
		cursor = page.NextBeforeSeq
	}
}
