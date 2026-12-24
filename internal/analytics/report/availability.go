package report

import (
	"cmp"
	"slices"
	"time"
)

// Term is one element of a FEM 9.222 availability sum: its downtime in seconds
// and its weight k (1 in series, 1/n for one of n identical parallel parts).
type Term struct {
	K        float64
	Downtime float64
}

// EtaE is FEM 9.222 (3.6) availability over a service time tE (seconds):
// eta = (tE - sum(k_i * tA_i)) / tE. It is nil when there is no service time to
// take a ratio of. With tBtr in place of tE and the downtime inside operating
// time it is eta_Btr.
func EtaE(tE float64, terms []Term) *float64 {
	if tE <= 0 {
		return nil
	}
	var down float64
	for _, t := range terms {
		down += t.K * t.Downtime
	}
	eta := (tE - down) / tE
	return &eta
}

// interval is [from, to) with closed saying a following non-HELD fact ended it.
type interval struct {
	from, to time.Time
	closed   bool
}

func (i interval) seconds() float64 { return i.to.Sub(i.from).Seconds() }

// clip is the intersection of i and [from, to); the zero interval when empty.
func (i interval) clip(from, to time.Time) interval {
	lo, hi := i.from, i.to
	if from.After(lo) {
		lo = from
	}
	if to.Before(hi) {
		hi = to
	}
	if !hi.After(lo) {
		return interval{}
	}
	return interval{from: lo, to: hi, closed: i.closed}
}

// heldIntervals turns one unit's state changes into its HELD intervals: from
// the HELD fact to the next fact of another state, or to asOf while it is still
// held (open). Changes are ordered by instant first. A repeated HELD does not
// restart the interval; an automatic retry that never enters HELD is not a
// fault (FEM 9.222 4.6.3).
func heldIntervals(changes []UnitChange, asOf time.Time) []interval {
	sorted := slices.Clone(changes)
	slices.SortStableFunc(sorted, func(a, b UnitChange) int { return a.At.Compare(b.At) })
	var out []interval
	var open *time.Time
	for _, c := range sorted {
		held := c.State == HeldState()
		if held && open == nil {
			at := c.At
			open = &at
			continue
		}
		if !held && open != nil {
			out = append(out, interval{from: *open, to: c.At, closed: true})
			open = nil
		}
	}
	if open != nil && asOf.After(*open) {
		out = append(out, interval{from: *open, to: asOf})
	}
	return out
}

// operatingIntervals turns one AS/RS's capacity samples into the intervals with
// open_jobs > 0: each sample holds until the next one (the last until asOf).
func operatingIntervals(samples []CapacitySample, asOf time.Time) []interval {
	sorted := slices.Clone(samples)
	slices.SortStableFunc(sorted, func(a, b CapacitySample) int { return a.At.Compare(b.At) })
	var out []interval
	for i, s := range sorted {
		if s.OpenJobs <= 0 {
			continue
		}
		end := asOf
		if i+1 < len(sorted) {
			end = sorted[i+1].At
		}
		if end.After(s.At) {
			out = append(out, interval{from: s.At, to: end})
		}
	}
	return out
}

// sumSeconds is the total length of the intervals clipped to [from, to).
func sumSeconds(is []interval, from, to time.Time) float64 {
	var s float64
	for _, i := range is {
		s += i.clip(from, to).seconds()
	}
	return s
}

// overlapSeconds is the length of (a ∩ b) clipped to [from, to), for two sets of
// disjoint intervals.
func overlapSeconds(a, b []interval, from, to time.Time) float64 {
	var s float64
	for _, x := range a {
		cx := x.clip(from, to)
		if cx.seconds() == 0 {
			continue
		}
		for _, y := range b {
			s += cx.clip(y.from, y.to).seconds()
		}
	}
	return s
}

// unitCount is how many identical units the AS/RS has: the larger of the
// newest sampled units_total at or before `to` and the distinct units seen.
func unitCount(samples []CapacitySample, seen int, to time.Time) int {
	n := seen
	var newest *CapacitySample
	for i := range samples {
		s := &samples[i]
		if s.At.After(to) {
			continue
		}
		if newest == nil || s.At.After(newest.At) {
			newest = s
		}
	}
	if newest != nil {
		n = max(n, newest.UnitsTotal)
	}
	return n
}

// Availability is the FEM 9.222 block of one AS/RS on one day. Seconds are
// element-seconds where noted. Every ratio is nil when its denominator is zero
// or the inputs it needs do not exist: never a zero standing in for "unknown".
type Availability struct {
	// Units is n, the identical aisles/units (k = 1/n).
	Units int
	// ObservedSeconds is tE: the day's window up to now. Unattended time (tR)
	// is not published, so none is subtracted.
	ObservedSeconds float64
	// OperatingSeconds is tBtr: seconds with open_jobs > 0.
	OperatingSeconds float64
	// DowntimeSeconds is the sum of tA_i over the units (element-seconds).
	DowntimeSeconds float64
	// Faults is the HELD intervals that closed inside the window.
	Faults int
	// EtaE and EtaBtr are eta_E = (tE - sum k*tA)/tE and eta_Btr, the same over
	// operating time with the downtime that fell inside it.
	EtaE, EtaBtr *float64
	// MTTRSeconds = mean(tA) of the faults closed in the window (the whole
	// fault, not its clipped part); MTBFSeconds = (n*tE - sum tA)/faults;
	// Availability = MTBF/(MTBF+MTTR).
	MTTRSeconds, MTBFSeconds, Availability *float64
}

// availability computes the block for one AS/RS over [from, to).
func availability(units map[string][]UnitChange, samples []CapacitySample, from, to time.Time) Availability {
	a := Availability{ObservedSeconds: to.Sub(from).Seconds()}
	held := map[string][]interval{}
	for id, ch := range units {
		held[id] = heldIntervals(ch, to)
	}
	operating := operatingIntervals(samples, to)
	a.OperatingSeconds = sumSeconds(operating, from, to)
	a.Units = unitCount(samples, len(units), to)
	if a.Units == 0 {
		return a
	}
	k := 1 / float64(a.Units)
	var terms, termsBtr []Term
	var closedSum float64
	for _, hs := range held {
		down := sumSeconds(hs, from, to)
		a.DowntimeSeconds += down
		terms = append(terms, Term{K: k, Downtime: down})
		termsBtr = append(termsBtr, Term{K: k, Downtime: overlapSeconds(hs, operating, from, to)})
		for _, h := range hs {
			if h.closed && !h.to.Before(from) && h.to.Before(to) {
				a.Faults++
				closedSum += h.seconds()
			}
		}
	}
	a.EtaE = EtaE(a.ObservedSeconds, terms)
	a.EtaBtr = EtaE(a.OperatingSeconds, termsBtr)
	if a.Faults > 0 {
		mttr := closedSum / float64(a.Faults)
		mtbf := (float64(a.Units)*a.ObservedSeconds - a.DowntimeSeconds) / float64(a.Faults)
		a.MTTRSeconds, a.MTBFSeconds = &mttr, &mtbf
		if mtbf+mttr > 0 {
			avail := mtbf / (mtbf + mttr)
			a.Availability = &avail
		}
	}
	return a
}

// byUnit groups one AS/RS's changes per unit.
func byUnit(changes []UnitChange) map[string][]UnitChange {
	out := map[string][]UnitChange{}
	for _, c := range changes {
		out[c.UnitID] = append(out[c.UnitID], c)
	}
	return out
}

// sortedKeys is the keys of m in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, cmp.Compare[string])
	return keys
}
