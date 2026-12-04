package features_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	kafkago "github.com/segmentio/kafka-go"

	inboundkafka "github.com/IQVO/asrs-control/internal/adapters/inbound/kafka"
	"github.com/IQVO/asrs-control/internal/adapters/inbound/reportshttp"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/analyticsstore"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/events"
	"github.com/IQVO/asrs-control/internal/application/outbox"
)

// analyticsState is the analytics read side of one scenario: the REAL outbox
// encoder writes the CloudEvents of the use cases' events, the REAL projector
// consumer decodes and projects them into the in-memory twin of the analytical
// store, and the REAL reports router answers over it. Nothing is stubbed in
// between.
type analyticsState struct {
	store    *analyticsstore.MemoryStore
	consumer *inboundkafka.AnalyticsConsumer
	fed      int // the domain events already encoded and read
	status   int
	raw      string
	body     map[string]any
}

// capture is the outbox write side the real Sink appends to.
type capture struct{ msgs []outbox.Message }

func (c *capture) Insert(_ context.Context, msgs ...outbox.Message) error {
	c.msgs = append(c.msgs, msgs...)
	return nil
}

// discardDLQ fails the scenario: every event the real publisher writes must be
// projectable, so a dead letter here is a contract break between the two.
type discardDLQ struct{}

func (discardDLQ) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	cause := ""
	for _, h := range msgs[0].Headers {
		if h.Key == "x-dlq-error" {
			cause = string(h.Value)
		}
	}
	return fmt.Errorf("a published event was dead-lettered by the analytics projector: %s", cause)
}
func (discardDLQ) Close() error { return nil }

// reportsNow is "now" of the reports under test: the morning after the
// scenarios' day 2026-11-20, so the observed time of that day is complete and
// the freshness lag is the time since the last event.
var reportsNow = time.Date(2026, 11, 21, 6, 0, 0, 0, time.UTC)

func (w *world) advance(minutes int) error {
	w.clock.Advance(time.Duration(minutes) * time.Minute)
	return nil
}

// projectorReads encodes the events published since the last read through the
// real Sink and hands each analytics-twin message to the projector exactly as
// the Kafka loop would.
func (w *world) projectorReads() error {
	a := &w.an
	if a.store == nil {
		a.store = analyticsstore.NewMemoryStore()
		a.consumer = &inboundkafka.AnalyticsConsumer{Projection: a.store, DLQ: discardDLQ{}, Topic: inboundkafka.OwnAnalyticsTopic,
			DLQTopic: inboundkafka.AnalyticsDLQTopic, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	}
	all := w.events.All()
	fresh := all[a.fed:]
	a.fed = len(all)
	var out capture
	n := 0
	sink := events.NewSink(&out, func() string { n++; return fmt.Sprintf("evt-%d-%d", a.fed, n) })
	if err := sink.Append(context.Background(), fresh...); err != nil {
		return err
	}
	for _, m := range out.msgs {
		if m.Topic != events.TopicAnalytics {
			continue
		}
		if err := a.consumer.HandleMessage(context.Background(), kafkago.Message{Topic: m.Topic, Key: m.Key, Value: m.Value}); err != nil {
			return err
		}
	}
	return nil
}

func (w *world) requestReport(from, to, asrs string) error {
	a := &w.an
	if a.store == nil {
		if err := w.projectorReads(); err != nil {
			return err
		}
	}
	srv := &reportshttp.Server{Reader: a.store, Now: func() time.Time { return reportsNow }}
	target := "/reports/asrs-performance?from=" + from + "&to=" + to
	if asrs != "" {
		target += "&asrs_id=" + asrs
	}
	rec := httptest.NewRecorder()
	reportshttp.NewRouter(srv, slog.New(slog.NewTextHandler(io.Discard, nil)), "").ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil))
	a.status, a.raw, a.body = rec.Code, rec.Body.String(), nil
	return json.Unmarshal(rec.Body.Bytes(), &a.body)
}

func (w *world) report(from, to string) error { return w.requestReport(from, to, "") }

func (w *world) reportFor(from, to, asrs string) error { return w.requestReport(from, to, asrs) }

func (w *world) reportAnswers(code int) error {
	if w.an.status != code {
		return fmt.Errorf("the report answered %d (%s), want %d", w.an.status, w.an.raw, code)
	}
	return nil
}

func (w *world) rows() []any { rows, _ := w.an.body["rows"].([]any); return rows }

func (w *world) reportRows(n int) error {
	if got := len(w.rows()); got != n {
		return fmt.Errorf("the report has %d rows, want %d: %s", got, n, w.an.raw)
	}
	return nil
}

func (w *world) rowFor(asrs, day string) (map[string]any, error) {
	for _, r := range w.rows() {
		row, _ := r.(map[string]any)
		if row["asrs_id"] == asrs && row["day"] == day {
			return row, nil
		}
	}
	return nil, fmt.Errorf("no row for %s on %s in %s", asrs, day, w.an.raw)
}

// lookup follows a dotted path ("availability.eta_e") in a decoded body.
func lookup(m map[string]any, path string) (any, bool) {
	var cur any = m
	for _, seg := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[seg]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func matches(got any, want string) bool {
	switch v := got.(type) {
	case nil:
		return want == "null"
	case float64:
		f, err := strconv.ParseFloat(want, 64)
		return err == nil && math.Abs(v-f) < 1e-4
	default:
		return fmt.Sprint(v) == want
	}
}

func (w *world) rowShows(asrs, day string, table *godog.Table) error {
	row, err := w.rowFor(asrs, day)
	if err != nil {
		return err
	}
	for _, r := range table.Rows {
		field, want := r.Cells[0].Value, r.Cells[1].Value
		got, ok := lookup(row, field)
		if !ok || !matches(got, want) {
			return fmt.Errorf("%s on %s: %s = %v (present %v), want %s", asrs, day, field, got, ok, want)
		}
	}
	return nil
}

func (w *world) freshnessUnknown() error {
	f, _ := w.an.body["freshness"].(map[string]any)
	if f["as_of"] != nil || f["lag_seconds"] != nil {
		return fmt.Errorf("freshness = %v, want unknown", f)
	}
	return nil
}

func (w *world) freshnessBehind(sec int) error {
	f, _ := w.an.body["freshness"].(map[string]any)
	if f["lag_seconds"] != float64(sec) {
		return fmt.Errorf("freshness = %v, want %d seconds", f, sec)
	}
	return nil
}

func (w *world) notYet(kpi string) error {
	list, _ := w.an.body["not_yet"].([]any)
	for _, k := range list {
		if m, _ := k.(map[string]any); m["kpi"] == kpi && m["needs"] != "" {
			return nil
		}
	}
	return fmt.Errorf("%s is not listed as not yet: %v", kpi, list)
}

func (w *world) bodyHasNoFreeText() error {
	for _, banned := range []string{"reference", "scanned_container_id", "plc_timestamp"} {
		if strings.Contains(w.an.raw, banned) {
			return fmt.Errorf("the report body names %q: %s", banned, w.an.raw)
		}
	}
	return nil
}

func registerAnalyticsSteps(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the clock advances (\d+) minutes?$`, w.advance)
	sc.Step(`^the analytics projector has read the published events$`, w.projectorReads)
	sc.Step(`^the AS/RS performance report is requested from "([^"]*)" to "([^"]*)"$`, w.report)
	sc.Step(`^the AS/RS performance report is requested from "([^"]*)" to "([^"]*)" for "([^"]*)"$`, w.reportFor)
	sc.Step(`^the report answers (\d+)$`, w.reportAnswers)
	sc.Step(`^the report has (\d+) rows?$`, w.reportRows)
	sc.Step(`^the report row of "([^"]*)" on "([^"]*)" shows:$`, w.rowShows)
	sc.Step(`^the report freshness is unknown$`, w.freshnessUnknown)
	sc.Step(`^the report freshness is (\d+) seconds behind$`, w.freshnessBehind)
	sc.Step(`^the report lists "([^"]*)" as not yet computable$`, w.notYet)
	sc.Step(`^the report body names no reference, scanned container or PLC timestamp$`, w.bodyHasNoFreeText)
}
