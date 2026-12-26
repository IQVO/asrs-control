package reportshttp

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/IQVO/asrs-control/internal/errdesc"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// Wire bodies (snake_case, apis/openapi.yaml tag `reports`). A figure with no
// defined value is an explicit null, never a zero and never omitted.

type reasonBody struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type portBody struct {
	PortID              string `json:"port_id"`
	ContainersStored    int    `json:"containers_stored"`
	ContainersPresented int    `json:"containers_presented"`
}

// subPeriodsBody is FEM 9.222 tA1..tA4. Every field is null until the WF-2
// alarm lifecycle publishes the instants that separate them.
type subPeriodsBody struct {
	TA1Seconds *float64 `json:"ta1_seconds"`
	TA2Seconds *float64 `json:"ta2_seconds"`
	TA3Seconds *float64 `json:"ta3_seconds"`
	TA4Seconds *float64 `json:"ta4_seconds"`
}

type availabilityBody struct {
	Units              int            `json:"units"`
	ObservedSeconds    float64        `json:"observed_seconds"`
	OperatingSeconds   float64        `json:"operating_seconds"`
	DowntimeSeconds    float64        `json:"downtime_seconds"`
	Faults             int            `json:"faults"`
	EtaE               *float64       `json:"eta_e"`
	EtaBtr             *float64       `json:"eta_btr"`
	MTTRSeconds        *float64       `json:"mttr_seconds"`
	MTBFSeconds        *float64       `json:"mtbf_seconds"`
	Availability       *float64       `json:"availability"`
	DowntimeSubPeriods subPeriodsBody `json:"downtime_sub_periods"`
}

type asrsRowBody struct {
	AsrsID              string           `json:"asrs_id"`
	Day                 string           `json:"day"`
	ContainersStored    int              `json:"containers_stored"`
	ContainersPresented int              `json:"containers_presented"`
	ThroughputPerHour   *float64         `json:"throughput_per_hour"`
	Ports               []portBody       `json:"ports"`
	JobsFailed          int              `json:"jobs_failed"`
	FailuresByReason    []reasonBody     `json:"failures_by_reason"`
	FailuresOther       int              `json:"failures_other"`
	Availability        availabilityBody `json:"availability"`
	PortUtilisation     *float64         `json:"port_utilisation"`
}

type notYetBody struct {
	KPI   string `json:"kpi"`
	Needs string `json:"needs"`
}

type asrsReportBody struct {
	From      string        `json:"from"`
	To        string        `json:"to"`
	AsrsID    *string       `json:"asrs_id"`
	Rows      []asrsRowBody `json:"rows"`
	NotYet    []notYetBody  `json:"not_yet"`
	Freshness freshnessBody `json:"freshness"`
}

func asrsBody(q report.Query, rows []report.AsrsRow, f report.Freshness) asrsReportBody {
	out := asrsReportBody{From: q.FirstDay(), To: q.LastDay(), Rows: make([]asrsRowBody, 0, len(rows)), Freshness: freshnessOf(f)}
	if q.AsrsID != "" {
		out.AsrsID = &q.AsrsID
	}
	for _, ny := range report.NotYet() {
		out.NotYet = append(out.NotYet, notYetBody{KPI: ny.KPI, Needs: ny.Needs})
	}
	for _, r := range rows {
		out.Rows = append(out.Rows, rowBody(r))
	}
	return out
}

func rowBody(r report.AsrsRow) asrsRowBody {
	ports := make([]portBody, 0, len(r.Ports))
	for _, p := range r.Ports {
		ports = append(ports, portBody{PortID: p.PortID, ContainersStored: p.Stored, ContainersPresented: p.Presented})
	}
	reasons := make([]reasonBody, 0, len(r.FailuresByReason))
	for _, k := range r.FailuresByReason {
		reasons = append(reasons, reasonBody{Reason: k.Kind, Count: k.Count})
	}
	a := r.Availability
	return asrsRowBody{
		AsrsID: r.AsrsID, Day: report.FormatDay(r.Day),
		ContainersStored: r.ContainersStored, ContainersPresented: r.ContainersPresented, ThroughputPerHour: r.ThroughputPerHour,
		Ports: ports, JobsFailed: r.JobsFailed, FailuresByReason: reasons, FailuresOther: r.FailuresOther,
		Availability: availabilityBody{
			Units: a.Units, ObservedSeconds: a.ObservedSeconds, OperatingSeconds: a.OperatingSeconds, DowntimeSeconds: a.DowntimeSeconds,
			Faults: a.Faults, EtaE: a.EtaE, EtaBtr: a.EtaBtr, MTTRSeconds: a.MTTRSeconds, MTBFSeconds: a.MTBFSeconds, Availability: a.Availability,
		},
		PortUtilisation: r.PortUtilisation,
	}
}

type freshnessBody struct {
	AsOf       *time.Time `json:"as_of"`
	LagSeconds *float64   `json:"lag_seconds"`
}

func freshnessOf(f report.Freshness) freshnessBody {
	return freshnessBody{AsOf: f.AsOf, LagSeconds: f.LagSeconds}
}

// problem is one RFC 9457 problem type: its status, slug (also its stable `code`) and title.
type problem struct {
	status int
	slug   string
	title  string
}

var (
	invalidParameter      = problem{http.StatusBadRequest, "invalid-parameter", "Parameter is invalid"}
	invalidRange          = problem{http.StatusBadRequest, "invalid-report-range", "The report range is invalid"}
	notFound              = problem{http.StatusNotFound, "not-found", "Resource not found"}
	methodNotAllowed      = problem{http.StatusMethodNotAllowed, "method-not-allowed", "Method not allowed"}
	dependencyUnavailable = problem{http.StatusServiceUnavailable, "dependency-unavailable", "A runtime dependency is unavailable"}
	internalError         = problem{http.StatusInternalServerError, "internal-error", "Internal error"}
)

// problemBaseURI is the asrs-control problem type namespace (REST error
// catalogue); code is the stable slug.
const problemBaseURI = "https://errors.asrs-control.warehouse-systems.dev/"

type problemBody struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Code     string `json:"code"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
}

func writeProblem(w http.ResponseWriter, r *http.Request, p problem, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.status)
	_ = json.NewEncoder(w).Encode(problemBody{Type: problemBaseURI + p.slug, Title: p.title, Status: p.status, Code: p.slug, Detail: detail, Instance: r.URL.EscapedPath()})
}

// logSafe strips line breaks so a logged value cannot forge a log line.
var logSafe = strings.NewReplacer("\n", " ", "\r", " ")

// writeInternal logs err and answers a 500 whose detail never leaks it.
func writeInternal(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "report query failed", "error", errdesc.Describe(err), "path", logSafe.Replace(r.URL.Path))
	writeProblem(w, r, internalError, "an unexpected error occurred")
}
