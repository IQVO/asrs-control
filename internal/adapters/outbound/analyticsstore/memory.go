package analyticsstore

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// MemoryStore is the in-memory twin of Projection and Reader, for unit tests
// of the consumer and the reports. contract_test.go runs the SAME suite
// against it and against Postgres, so its behaviour cannot drift from the real
// store. The shipped binaries never construct it.
type MemoryStore struct {
	mu        sync.Mutex
	processed map[string]time.Time
	stored    map[string]memJob // by storage job id
	presented map[string]memJob
	failures  map[string]memFailure // by event id
	units     map[string]report.UnitChange
	capacity  map[string]report.CapacitySample
	blocks    map[string]report.PositionBlockRow // by block id
	// Fail, when set, is returned by the next Apply (and cleared), to drive
	// the consumer's transient and rejection paths.
	Fail error
}

type memJob struct {
	asrs, port string
	at         time.Time
}

type memFailure struct {
	asrs, reason string
	at           time.Time
}

// NewMemoryStore returns an empty twin.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		processed: map[string]time.Time{}, stored: map[string]memJob{}, presented: map[string]memJob{},
		failures: map[string]memFailure{}, units: map[string]report.UnitChange{}, capacity: map[string]report.CapacitySample{},
		blocks: map[string]report.PositionBlockRow{},
	}
}

var (
	_ report.Projection = (*MemoryStore)(nil)
	_ report.Reader     = (*MemoryStore)(nil)
)

// Apply implements report.Projection with the Postgres store's semantics: an
// event the schema's CHECKs would refuse is rejected before anything is
// recorded, a replay is a no-op, a storage job is counted once per kind.
func (m *MemoryStore) Apply(_ context.Context, e report.Event) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		err := m.Fail
		m.Fail = nil
		return false, err
	}
	if err := e.Validate(); err != nil {
		return false, fmt.Errorf("%w: %w", report.ErrRejected, err)
	}
	if _, seen := m.processed[e.EventID]; seen {
		return false, nil
	}
	m.processed[e.EventID] = e.At.UTC()
	at := e.OccurredAt.UTC()
	switch e.Kind {
	case report.KindContainerStored:
		if _, known := m.stored[e.JobID]; !known {
			m.stored[e.JobID] = memJob{asrs: e.AsrsID, port: e.PortID, at: at}
		}
	case report.KindContainerPresented:
		if _, known := m.presented[e.JobID]; !known {
			m.presented[e.JobID] = memJob{asrs: e.AsrsID, port: e.PortID, at: at}
		}
	case report.KindJobFailed:
		m.failures[e.EventID] = memFailure{asrs: e.AsrsID, reason: report.NormalizeReason(e.Reason), at: at}
	case report.KindUnitState:
		m.units[e.EventID] = report.UnitChange{AsrsID: e.AsrsID, UnitID: e.UnitID, State: report.NormalizeState(e.State), At: at}
	case report.KindPositionBlocked:
		b := m.blocks[e.BlockID]
		b.BlockID, b.AsrsID, b.StorageJobID, b.Reason, b.BlockedAt = e.BlockID, e.AsrsID, e.JobID, e.Reason, at
		m.blocks[e.BlockID] = b
	case report.KindPositionUnblocked:
		b := m.blocks[e.BlockID]
		b.BlockID, b.AsrsID, b.UnblockedAt = e.BlockID, e.AsrsID, &at
		m.blocks[e.BlockID] = b
	default: // Validate admitted only the capacity kind here
		m.capacity[e.EventID] = report.CapacitySample{AsrsID: e.AsrsID, At: at, UnitsTotal: e.UnitsTotal, OpenJobs: e.OpenJobs}
	}
	return true, nil
}

func utcDay(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

func (q queryOf) matches(asrs string, at time.Time) bool {
	return (q.AsrsID == "" || q.AsrsID == asrs) && at.Compare(q.From) >= 0 && at.Before(q.To)
}

type queryOf report.Query

// Throughput implements report.Reader.
func (m *MemoryStore) Throughput(_ context.Context, rq report.Query) ([]report.PortDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := queryOf(rq)
	type key struct {
		asrs, port string
		day        time.Time
	}
	acc := map[key]*report.PortDay{}
	add := func(jobs map[string]memJob, isStore bool) {
		for _, j := range jobs {
			if !q.matches(j.asrs, j.at) {
				continue
			}
			k := key{j.asrs, j.port, utcDay(j.at)}
			if acc[k] == nil {
				acc[k] = &report.PortDay{AsrsID: j.asrs, Day: k.day, PortID: j.port}
			}
			if isStore {
				acc[k].Stored++
			} else {
				acc[k].Presented++
			}
		}
	}
	add(m.stored, true)
	add(m.presented, false)
	out := make([]report.PortDay, 0, len(acc))
	for _, p := range acc {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AsrsID != b.AsrsID {
			return a.AsrsID < b.AsrsID
		}
		if !a.Day.Equal(b.Day) {
			return a.Day.Before(b.Day)
		}
		return a.PortID < b.PortID
	})
	return out, nil
}

// Failures implements report.Reader.
func (m *MemoryStore) Failures(_ context.Context, rq report.Query) ([]report.FailureDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := queryOf(rq)
	type key struct {
		asrs, reason string
		day          time.Time
	}
	counts := map[key]int{}
	for _, f := range m.failures {
		if q.matches(f.asrs, f.at) {
			counts[key{f.asrs, f.reason, utcDay(f.at)}]++
		}
	}
	out := make([]report.FailureDay, 0, len(counts))
	for k, n := range counts {
		out = append(out, report.FailureDay{AsrsID: k.asrs, Day: k.day, Reason: k.reason, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AsrsID != b.AsrsID {
			return a.AsrsID < b.AsrsID
		}
		if !a.Day.Equal(b.Day) {
			return a.Day.Before(b.Day)
		}
		return a.Reason < b.Reason
	})
	return out, nil
}

// UnitStates implements report.Reader: the changes in the range plus, per
// unit, the newest change before it.
func (m *MemoryStore) UnitStates(_ context.Context, rq report.Query) ([]report.UnitChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := queryOf(rq)
	type unit struct{ asrs, id string }
	carry := map[unit]report.UnitChange{}
	var out []report.UnitChange
	for _, c := range m.units {
		if q.AsrsID != "" && q.AsrsID != c.AsrsID {
			continue
		}
		switch {
		case c.At.Before(q.From):
			if cur, ok := carry[unit{c.AsrsID, c.UnitID}]; !ok || c.At.After(cur.At) {
				carry[unit{c.AsrsID, c.UnitID}] = c
			}
		case c.At.Before(q.To):
			out = append(out, c)
		}
	}
	for _, c := range carry {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AsrsID != b.AsrsID {
			return a.AsrsID < b.AsrsID
		}
		if a.UnitID != b.UnitID {
			return a.UnitID < b.UnitID
		}
		return a.At.Before(b.At)
	})
	return nonNil(out), nil
}

// Capacity implements report.Reader: the samples in the range plus, per AS/RS,
// the newest sample before it.
func (m *MemoryStore) Capacity(_ context.Context, rq report.Query) ([]report.CapacitySample, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := queryOf(rq)
	carry := map[string]report.CapacitySample{}
	var out []report.CapacitySample
	for _, c := range m.capacity {
		if q.AsrsID != "" && q.AsrsID != c.AsrsID {
			continue
		}
		switch {
		case c.At.Before(q.From):
			if cur, ok := carry[c.AsrsID]; !ok || c.At.After(cur.At) {
				carry[c.AsrsID] = c
			}
		case c.At.Before(q.To):
			out = append(out, c)
		}
	}
	for _, c := range carry {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.AsrsID != b.AsrsID {
			return a.AsrsID < b.AsrsID
		}
		return a.At.Before(b.At)
	})
	return nonNil(out), nil
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// LastEventAt implements report.Reader.
func (m *MemoryStore) LastEventAt(context.Context) (*time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var last *time.Time
	for _, at := range m.processed {
		if last == nil || at.After(*last) {
			a := at
			last = &a
		}
	}
	return last, nil
}

// Ping is the twin's readiness check: always ready.
func (m *MemoryStore) Ping(context.Context) error { return nil }

var _ report.BlockHistory = (*MemoryStore)(nil)

// PositionBlocks implements report.BlockHistory.
func (m *MemoryStore) PositionBlocks(_ context.Context, asrsID string) ([]report.PositionBlockRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []report.PositionBlockRow{}
	for _, b := range m.blocks {
		if b.AsrsID == asrsID {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b report.PositionBlockRow) int {
		return cmp.Or(a.BlockedAt.Compare(b.BlockedAt), cmp.Compare(a.BlockID, b.BlockID))
	})
	return out, nil
}
