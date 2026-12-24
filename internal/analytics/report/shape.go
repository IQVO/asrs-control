package report

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// KindCount is a count of one code (a failure reason).
type KindCount struct {
	Kind  string
	Count int
}

// PortCount is the containers stored and presented through one port.
type PortCount struct {
	PortID    string
	Stored    int
	Presented int
}

// AsrsRow is one UTC day of one AS/RS in the AS/RS performance report. Days are
// sparse: a day with no fact and no fault has no row.
type AsrsRow struct {
	AsrsID string
	Day    time.Time

	ContainersStored    int
	ContainersPresented int
	// ThroughputPerHour is (stored + presented) over the observed hours of the
	// day (the day's window up to now); nil when that window is empty.
	ThroughputPerHour *float64
	Ports             []PortCount

	JobsFailed int
	// FailuresByReason lists at most MaxFailureKinds reasons, most frequent
	// first (ties by reason); FailuresOther counts the failures left out.
	FailuresByReason []KindCount
	FailuresOther    int

	Availability Availability

	// PortUtilisation is always nil: it needs storagejob.PortReleased, which is
	// not published (NotYet). It is a field so the wire shape is fixed.
	PortUtilisation *float64
}

// Inputs is what the reader answered for one report.
type Inputs struct {
	Throughput []PortDay
	Failures   []FailureDay
	Units      []UnitChange
	Capacity   []CapacitySample
}

// Build computes the rows, ordered by AS/RS then day, for the days of rg. now
// closes the open end of the present day: the observed time of a day is its
// window up to min(day end, now). A nil or empty input yields an empty,
// non-nil slice.
func Build(in Inputs, rg Range, now time.Time) []AsrsRow {
	out := []AsrsRow{}
	ids := map[string]bool{}
	for _, p := range in.Throughput {
		ids[p.AsrsID] = true
	}
	for _, f := range in.Failures {
		ids[f.AsrsID] = true
	}
	for _, u := range in.Units {
		ids[u.AsrsID] = true
	}
	for _, c := range in.Capacity {
		ids[c.AsrsID] = true
	}
	for _, id := range sortedKeys(ids) {
		out = append(out, asrsRows(id, in, rg, now)...)
	}
	return out
}

// asrsRows is the rows of one AS/RS.
func asrsRows(id string, in Inputs, rg Range, now time.Time) []AsrsRow {
	var units []UnitChange
	for _, u := range in.Units {
		if u.AsrsID == id {
			units = append(units, u)
		}
	}
	var samples []CapacitySample
	for _, c := range in.Capacity {
		if c.AsrsID == id {
			samples = append(samples, c)
		}
	}
	perUnit := byUnit(units)
	var rows []AsrsRow
	for day := rg.From; day.Before(rg.To); day = day.Add(24 * time.Hour) {
		end := day.Add(24 * time.Hour)
		observedEnd := end
		if now.Before(end) {
			observedEnd = now
		}
		if !observedEnd.After(day) {
			continue
		}
		row := AsrsRow{AsrsID: id, Day: day}
		active := row.addFacts(id, in, day)
		if !active && !touches(units, samples, perUnit, day, end, observedEnd) {
			continue
		}
		row.Availability = availability(perUnit, samples, day, observedEnd)
		hours := observedEnd.Sub(day).Hours()
		tp := float64(row.ContainersStored+row.ContainersPresented) / hours
		row.ThroughputPerHour = &tp
		rows = append(rows, row)
	}
	return rows
}

// addFacts folds the day's throughput and failures into the row and reports
// whether there was any.
func (r *AsrsRow) addFacts(id string, in Inputs, day time.Time) bool {
	ports := map[string]*PortCount{}
	for _, p := range in.Throughput {
		if p.AsrsID != id || !p.Day.Equal(day) {
			continue
		}
		pc := ports[p.PortID]
		if pc == nil {
			pc = &PortCount{PortID: p.PortID}
			ports[p.PortID] = pc
		}
		pc.Stored += p.Stored
		pc.Presented += p.Presented
		r.ContainersStored += p.Stored
		r.ContainersPresented += p.Presented
	}
	r.Ports = make([]PortCount, 0, len(ports))
	for _, pid := range sortedKeys(ports) {
		r.Ports = append(r.Ports, *ports[pid])
	}
	byReason := map[string]int{}
	for _, f := range in.Failures {
		if f.AsrsID == id && f.Day.Equal(day) {
			byReason[f.Reason] += f.Count
		}
	}
	var kinds []KindCount
	for _, reason := range sortedKeys(byReason) {
		kinds = append(kinds, KindCount{Kind: reason, Count: byReason[reason]})
	}
	r.FailuresByReason, r.FailuresOther = BoundKinds(kinds, MaxFailureKinds())
	r.JobsFailed = r.FailuresOther
	for _, k := range r.FailuresByReason {
		r.JobsFailed += k.Count
	}
	return len(ports) > 0 || len(byReason) > 0
}

// touches reports whether a state change or capacity sample falls in the day,
// or a HELD interval overlaps it.
func touches(units []UnitChange, samples []CapacitySample, perUnit map[string][]UnitChange, day, end, observedEnd time.Time) bool {
	for _, u := range units {
		if !u.At.Before(day) && u.At.Before(end) {
			return true
		}
	}
	for _, s := range samples {
		if !s.At.Before(day) && s.At.Before(end) {
			return true
		}
	}
	for _, ch := range perUnit {
		if sumSeconds(heldIntervals(ch, observedEnd), day, observedEnd) > 0 {
			return true
		}
	}
	return false
}

// BoundKinds lists at most limit kinds, most frequent first (ties by kind),
// and returns the number of items of the kinds left out. The input is not
// modified; the result is never nil.
func BoundKinds(counts []KindCount, limit int) (top []KindCount, other int) {
	sorted := slices.Clone(counts)
	slices.SortFunc(sorted, func(a, b KindCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Kind, b.Kind))
	})
	cut := min(limit, len(sorted))
	for _, k := range sorted[cut:] {
		other += k.Count
	}
	return append([]KindCount{}, sorted[:cut]...), other
}

// Freshness is the projection's freshness: AsOf is the CloudEvents time of the
// newest event applied and LagSeconds is now - AsOf. Both are nil while the
// projection has applied nothing.
type Freshness struct {
	AsOf       *time.Time
	LagSeconds *float64
}

// ComputeFreshness derives the lag from the newest applied event time. A clock
// that is behind the event (skew) reads as zero lag, never negative.
func ComputeFreshness(asOf *time.Time, now time.Time) Freshness {
	if asOf == nil {
		return Freshness{}
	}
	// math.Max, not `if lag < 0`: both yield 0 at the boundary, which would
	// leave an equivalent `<` -> `<=` mutant.
	lag := math.Max(0, now.Sub(*asOf).Seconds())
	utc := asOf.UTC()
	return Freshness{AsOf: &utc, LagSeconds: &lag}
}
