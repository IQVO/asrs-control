package analyticsstore_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/adapters/outbound/analyticsstore"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

var rpDay = time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)

// rpFacts draws a stream of published facts with unique CloudEvents ids and distinct business
// instants. A storage job's ContainerStored / ContainerPresentedAtPort may be published twice under
// two ids (the same fact again: it counts once per kind).
func rpFacts(t *rapid.T) []report.Event {
	n := rapid.IntRange(1, 30).Draw(t, "facts")
	var out []report.Event
	for i := range n {
		at := rpDay.Add(time.Duration(i*37+rapid.IntRange(0, 30).Draw(t, "jitter")) * time.Minute)
		e := report.Event{EventID: fmt.Sprintf("evt-%d", i), At: at.Add(time.Minute), OccurredAt: at,
			AsrsID: rapid.SampledFrom([]string{"ASRS1", "ASRS2"}).Draw(t, "asrs")}
		switch k := rapid.IntRange(0, 4).Draw(t, "kind"); k {
		case 0, 1:
			job := rapid.IntRange(1, 4).Draw(t, "job")
			// one fact per job and kind: port, asrs and instant follow from the job id
			e.JobID, e.ContainerID, e.AsrsID = fmt.Sprintf("sj-%d", job), fmt.Sprintf("C%d", job), "ASRS1"
			e.OccurredAt = rpDay.Add(time.Duration(job) * time.Hour)
			e.PortID = fmt.Sprintf("P%d", job%2)
			e.Kind = report.KindContainerStored
			if k == 1 {
				e.Kind, e.ScanResult, e.OccurredAt = report.KindContainerPresented, "READ", e.OccurredAt.Add(time.Minute)
			}
		case 2:
			e.Kind, e.JobID, e.JobKind = report.KindJobFailed, fmt.Sprintf("sj-f%d", i), rapid.SampledFrom([]string{"STORE", "RETRIEVE"}).Draw(t, "jobKind")
			e.Reason = rapid.SampledFrom([]string{"EQUIPMENT_FAULT", "CANCELLED", "SOMETHING_NEW"}).Draw(t, "reason")
		case 3:
			e.Kind, e.UnitID = report.KindUnitState, "A1"
			e.State = rapid.SampledFrom([]string{"IDLE", "EXECUTE", "HELD"}).Draw(t, "state")
		default:
			e.Kind, e.UnitsTotal, e.OpenJobs = report.KindCapacity, 2, rapid.IntRange(0, 9).Draw(t, "openJobs")
			e.UnitsAvailable = rapid.IntRange(0, 2).Draw(t, "available")
		}
		out = append(out, e)
	}
	return out
}

// rpReports is everything the readers answer over the whole range.
type rpReports struct {
	Throughput []report.PortDay
	Failures   []report.FailureDay
	Units      []report.UnitChange
	Capacity   []report.CapacitySample
	Last       *time.Time
}

func rpRead(t *rapid.T, s *analyticsstore.MemoryStore) rpReports {
	ctx := context.Background()
	q := report.Query{Range: report.Range{From: rpDay, To: rpDay.Add(48 * time.Hour)}}
	var r rpReports
	var err [5]error
	r.Throughput, err[0] = s.Throughput(ctx, q)
	r.Failures, err[1] = s.Failures(ctx, q)
	r.Units, err[2] = s.UnitStates(ctx, q)
	r.Capacity, err[3] = s.Capacity(ctx, q)
	r.Last, err[4] = s.LastEventAt(ctx)
	for _, e := range err {
		if e != nil {
			t.Fatalf("read: %v", e)
		}
	}
	return r
}

func rpApply(t *rapid.T, s *analyticsstore.MemoryStore, e report.Event, wantApplied bool) {
	applied, err := s.Apply(context.Background(), e)
	if err != nil || applied != wantApplied {
		t.Fatalf("Apply(%s %s) = %v, %v; want applied=%v", e.Kind, e.EventID, applied, err, wantApplied)
	}
}

// TestProjectionReplayProp (class C, ADR 0006): the analytics projection is a function of the SET
// of facts. Replaying the stream in any order, with any CloudEvent delivered again under its id
// (Apply answers "not applied" and changes nothing), gives the same throughput, failures, unit
// states, capacity samples and freshness as the stream applied once in order. Position blocks are
// left out: a block's release must follow its block.
func TestProjectionReplayProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		facts := rpFacts(t)
		once := analyticsstore.NewMemoryStore()
		for _, e := range facts {
			rpApply(t, once, e, true)
		}
		want := rpRead(t, once)

		replayed := analyticsstore.NewMemoryStore()
		order := rapid.Permutation(facts).Draw(t, "order")
		for i, e := range order {
			rpApply(t, replayed, e, true)
			if rapid.IntRange(0, 3).Draw(t, "redeliver") == 0 { // a redelivery of a fact delivered before
				rpApply(t, replayed, rapid.SampledFrom(order[:i+1]).Draw(t, "again"), false)
			}
		}
		if got := rpRead(t, replayed); !reflect.DeepEqual(got, want) {
			t.Fatalf("replayed out of order with redeliveries:\n got %+v\nwant %+v", got, want)
		}
	})
}
