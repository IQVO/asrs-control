package reportshttp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/asrs-control/internal/adapters/inbound/reportshttp"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// fakeReader answers fixed aggregates and records the query it was asked for.
type fakeReader struct {
	throughput []report.PortDay
	failures   []report.FailureDay
	units      []report.UnitChange
	capacity   []report.CapacitySample
	last       *time.Time
	err        error
	asked      report.Query
}

func (f *fakeReader) Throughput(_ context.Context, q report.Query) ([]report.PortDay, error) {
	f.asked = q
	return f.throughput, f.err
}

func (f *fakeReader) Failures(context.Context, report.Query) ([]report.FailureDay, error) {
	return f.failures, f.err
}

func (f *fakeReader) UnitStates(context.Context, report.Query) ([]report.UnitChange, error) {
	return f.units, f.err
}

func (f *fakeReader) Capacity(context.Context, report.Query) ([]report.CapacitySample, error) {
	return f.capacity, f.err
}

func (f *fakeReader) LastEventAt(context.Context) (*time.Time, error) { return f.last, f.err }

type fakePing struct{ err error }

func (p fakePing) Ping(context.Context) error { return p.err }

var (
	now  = time.Date(2026, 11, 8, 18, 30, 0, 0, time.UTC)
	nov3 = time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
)

func serve(t *testing.T, s *reportshttp.Server, method, target string) (int, string, map[string]any) {
	t.Helper()
	if s.Now == nil {
		s.Now = func() time.Time { return now }
	}
	h := reportshttp.NewRouter(s, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, target, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s %s: body %q is not JSON: %v", method, target, rec.Body.String(), err)
	}
	return rec.Code, rec.Header().Get("Content-Type"), body
}

func TestAsrsPerformanceReport(t *testing.T) {
	asOf := now.Add(-90 * time.Second)
	r := &fakeReader{
		throughput: []report.PortDay{{AsrsID: "ASRS1", Day: nov3, PortID: "IN1", Stored: 24, Presented: 0}},
		failures:   []report.FailureDay{{AsrsID: "ASRS1", Day: nov3, Reason: "EQUIPMENT_FAULT", Count: 2}},
		units: []report.UnitChange{
			{AsrsID: "ASRS1", UnitID: "A1", State: "HELD", At: nov3.Add(10 * time.Hour)},
			{AsrsID: "ASRS1", UnitID: "A1", State: "IDLE", At: nov3.Add(12 * time.Hour)},
		},
		capacity: []report.CapacitySample{{AsrsID: "ASRS1", At: nov3, UnitsTotal: 2, OpenJobs: 1}, {AsrsID: "ASRS1", At: nov3.Add(12 * time.Hour), UnitsTotal: 2}},
		last:     &asOf,
	}
	code, ct, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/asrs-performance?from=2026-11-03&to=2026-11-03&asrs_id=ASRS1")
	if code != http.StatusOK || ct != "application/json" {
		t.Fatalf("status %d content-type %s", code, ct)
	}
	want := map[string]any{
		"from": "2026-11-03", "to": "2026-11-03", "asrs_id": "ASRS1",
		"rows": []any{map[string]any{
			"asrs_id": "ASRS1", "day": "2026-11-03", "containers_stored": 24.0, "containers_presented": 0.0, "throughput_per_hour": 1.0,
			"ports":       []any{map[string]any{"port_id": "IN1", "containers_stored": 24.0, "containers_presented": 0.0}},
			"jobs_failed": 2.0, "failures_by_reason": []any{map[string]any{"reason": "EQUIPMENT_FAULT", "count": 2.0}}, "failures_other": 0.0,
			"availability": map[string]any{
				"units": 2.0, "observed_seconds": 86400.0, "operating_seconds": 43200.0, "downtime_seconds": 7200.0, "faults": 1.0,
				"eta_e": 1 - 3600.0/86400, "eta_btr": 1 - 3600.0/43200, "mttr_seconds": 7200.0, "mtbf_seconds": 2*86400.0 - 7200,
				"availability":         (2*86400.0 - 7200) / (2*86400.0 - 7200 + 7200),
				"downtime_sub_periods": map[string]any{"ta1_seconds": nil, "ta2_seconds": nil, "ta3_seconds": nil, "ta4_seconds": nil},
			},
			"port_utilisation": nil,
		}},
		"not_yet": []any{
			map[string]any{"kpi": "port_utilisation", "needs": report.NotYet()[0].Needs},
			map[string]any{"kpi": "downtime_sub_periods", "needs": report.NotYet()[1].Needs},
		},
		"freshness": map[string]any{"as_of": "2026-11-08T18:28:30Z", "lag_seconds": 90.0},
	}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %v\nwant %v", body, want)
	}
	if r.asked.AsrsID != "ASRS1" || !r.asked.From.Equal(nov3) || !r.asked.To.Equal(nov3.Add(24*time.Hour)) {
		t.Fatalf("asked = %+v", r.asked)
	}
}

func TestAsrsPerformanceDefaultsToTheThirtyDaysEndingTodayForEveryAsrs(t *testing.T) {
	_, _, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/asrs-performance")
	if body["from"] != "2026-10-10" || body["to"] != "2026-11-08" || body["asrs_id"] != nil {
		t.Fatalf("range = %v..%v asrs_id %v", body["from"], body["to"], body["asrs_id"])
	}
}

// An empty range is an empty rows array and null freshness, never an error or a
// null array; the documented nulls are still listed.
func TestAsrsPerformanceOfAnEmptyRange(t *testing.T) {
	code, _, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/asrs-performance")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if rows, ok := body["rows"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("rows = %#v, want []", body["rows"])
	}
	if ny, ok := body["not_yet"].([]any); !ok || len(ny) != 2 {
		t.Fatalf("not_yet = %#v", body["not_yet"])
	}
	want := map[string]any{"as_of": nil, "lag_seconds": nil}
	if !reflect.DeepEqual(body["freshness"], want) {
		t.Fatalf("freshness = %v, want explicit nulls", body["freshness"])
	}
}

func TestFreshness(t *testing.T) {
	_, _, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/freshness")
	if v, ok := body["as_of"]; !ok || v != nil || body["lag_seconds"] != nil {
		t.Fatalf("before the first event = %v, want explicit nulls", body)
	}
	asOf := now.Add(-90 * time.Second)
	_, _, body = serve(t, &reportshttp.Server{Reader: &fakeReader{last: &asOf}}, http.MethodGet, "/reports/freshness")
	if body["as_of"] != "2026-11-08T18:28:30Z" || body["lag_seconds"] != 90.0 {
		t.Fatalf("freshness = %v", body)
	}
}

func assertProblem(t *testing.T, code int, ct string, body map[string]any, wantCode int, wantSlug string) {
	t.Helper()
	if code != wantCode || ct != "application/problem+json" || body["code"] != wantSlug || body["status"] != float64(wantCode) ||
		body["type"] != "https://errors.asrs-control.warehouse-systems.dev/"+wantSlug || body["title"] == "" {
		t.Fatalf("got %d %s %v, want %d problem %s", code, ct, body, wantCode, wantSlug)
	}
}

func TestInvalidRangeIsAProblem(t *testing.T) {
	for _, q := range []string{"?from=2026-11-05&to=2026-11-04", "?from=nope", "?to=2026-13-01", "?from=2025-01-01&to=2026-11-01"} {
		code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/asrs-performance"+q)
		assertProblem(t, code, ct, body, http.StatusBadRequest, "invalid-report-range")
	}
}

func TestInvalidAsrsIDIsAProblem(t *testing.T) {
	for _, id := range []string{strings.Repeat("a", 129), "a%0Ab"} {
		code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/asrs-performance?asrs_id="+id)
		assertProblem(t, code, ct, body, http.StatusBadRequest, "invalid-parameter")
	}
	if code, _, _ := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/asrs-performance?asrs_id="+strings.Repeat("a", 128)); code != http.StatusOK {
		t.Fatalf("an id of exactly 128 characters is valid, got %d", code)
	}
}

func TestReaderFailureIsAnOpaque500(t *testing.T) {
	r := &fakeReader{err: errors.New("pq: password authentication failed for secret-role")}
	for _, path := range []string{"/reports/asrs-performance", "/reports/freshness"} {
		code, ct, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, path)
		assertProblem(t, code, ct, body, http.StatusInternalServerError, "internal-error")
		if strings.Contains(body["detail"].(string), "secret") {
			t.Fatalf("%s leaked the cause: %v", path, body)
		}
	}
}

// Each of the five reads can fail on its own; none may produce a partial 200.
func TestEveryReadFailureFailsTheWholeReport(t *testing.T) {
	boom := errors.New("down")
	for name, r := range map[string]*failingReader{
		"throughput": {throughput: boom}, "failures": {failures: boom}, "units": {units: boom}, "capacity": {capacity: boom}, "last event": {last: boom},
	} {
		code, ct, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/asrs-performance")
		if code != http.StatusInternalServerError {
			t.Errorf("%s: status %d, want 500", name, code)
		}
		assertProblem(t, code, ct, body, http.StatusInternalServerError, "internal-error")
	}
}

type failingReader struct{ throughput, failures, units, capacity, last error }

func (f *failingReader) Throughput(context.Context, report.Query) ([]report.PortDay, error) {
	return nil, f.throughput
}

func (f *failingReader) Failures(context.Context, report.Query) ([]report.FailureDay, error) {
	return nil, f.failures
}

func (f *failingReader) UnitStates(context.Context, report.Query) ([]report.UnitChange, error) {
	return nil, f.units
}

func (f *failingReader) Capacity(context.Context, report.Query) ([]report.CapacitySample, error) {
	return nil, f.capacity
}

func (f *failingReader) LastEventAt(context.Context) (*time.Time, error) { return nil, f.last }

func TestUnknownPathAndWriteMethodsAreProblems(t *testing.T) {
	code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/nope")
	assertProblem(t, code, ct, body, http.StatusNotFound, "not-found")
	code, ct, body = serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodPost, "/reports/asrs-performance")
	assertProblem(t, code, ct, body, http.StatusMethodNotAllowed, "method-not-allowed")
}

func TestHealthAndReadiness(t *testing.T) {
	if code, _, body := serve(t, &reportshttp.Server{}, http.MethodGet, "/healthz"); code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("healthz = %d %v", code, body)
	}
	if code, _, body := serve(t, &reportshttp.Server{Ping: fakePing{}}, http.MethodGet, "/readyz"); code != http.StatusOK || body["status"] != "ready" {
		t.Fatalf("readyz = %d %v", code, body)
	}
	code, ct, body := serve(t, &reportshttp.Server{Ping: fakePing{err: errors.New("down")}}, http.MethodGet, "/readyz")
	assertProblem(t, code, ct, body, http.StatusServiceUnavailable, "dependency-unavailable")
	draining := &reportshttp.Server{}
	draining.SetNotReady()
	if code, _, body := serve(t, draining, http.MethodGet, "/readyz"); code != http.StatusServiceUnavailable || body["status"] != "not_ready" {
		t.Fatalf("draining readyz = %d %v", code, body)
	}
}
