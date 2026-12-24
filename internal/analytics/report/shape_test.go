package report_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

func TestBoundKinds(t *testing.T) {
	in := []report.KindCount{{Kind: "B", Count: 2}, {Kind: "A", Count: 2}, {Kind: "C", Count: 9}, {Kind: "D", Count: 1}}
	cases := []struct {
		limit     int
		wantTop   []report.KindCount
		wantOther int
	}{
		{0, []report.KindCount{}, 14},
		{1, []report.KindCount{{Kind: "C", Count: 9}}, 5},
		{3, []report.KindCount{{Kind: "C", Count: 9}, {Kind: "A", Count: 2}, {Kind: "B", Count: 2}}, 1}, // ties by kind
		{4, []report.KindCount{{Kind: "C", Count: 9}, {Kind: "A", Count: 2}, {Kind: "B", Count: 2}, {Kind: "D", Count: 1}}, 0},
		{5, []report.KindCount{{Kind: "C", Count: 9}, {Kind: "A", Count: 2}, {Kind: "B", Count: 2}, {Kind: "D", Count: 1}}, 0},
	}
	for _, c := range cases {
		top, other := report.BoundKinds(in, c.limit)
		if !reflect.DeepEqual(top, c.wantTop) || other != c.wantOther {
			t.Errorf("BoundKinds(limit %d) = %v, %d; want %v, %d", c.limit, top, other, c.wantTop, c.wantOther)
		}
	}
	if !reflect.DeepEqual(in, []report.KindCount{{Kind: "B", Count: 2}, {Kind: "A", Count: 2}, {Kind: "C", Count: 9}, {Kind: "D", Count: 1}}) {
		t.Fatalf("BoundKinds modified its input: %v", in)
	}
	if top, other := report.BoundKinds(nil, 5); top == nil || len(top) != 0 || other != 0 {
		t.Fatalf("empty = %#v, %d", top, other)
	}
}

func TestComputeFreshness(t *testing.T) {
	if f := report.ComputeFreshness(nil, now); f.AsOf != nil || f.LagSeconds != nil {
		t.Fatalf("nothing applied must give nil/nil, got %+v", f)
	}
	asOf := time.Date(2026, 11, 8, 18, 29, 0, 0, time.UTC) // now is 18:30 UTC
	f := report.ComputeFreshness(&asOf, now)
	if f.AsOf == nil || !f.AsOf.Equal(asOf) || f.AsOf.Location() != time.UTC || f.LagSeconds == nil || *f.LagSeconds != 60 {
		t.Fatalf("freshness = %+v", f)
	}
	future := now.Add(time.Minute)
	if f := report.ComputeFreshness(&future, now); *f.LagSeconds != 0 {
		t.Fatalf("a clock behind the event must read zero lag, got %v", *f.LagSeconds)
	}
}
