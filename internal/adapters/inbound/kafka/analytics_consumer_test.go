package kafka

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/IQVO/asrs-control/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// fakeProjection records the applied events; errs are returned one per Apply
// call first (nil entries succeed).
type fakeProjection struct {
	mu     sync.Mutex
	events []report.Event
	errs   []error
}

func (f *fakeProjection) Apply(_ context.Context, e report.Event) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return false, err
		}
	}
	f.events = append(f.events, e)
	return true, nil
}

var (
	eventTime   = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	businessAt  = time.Date(2026, 11, 3, 11, 30, 0, 0, time.UTC)
	businessRFC = "2026-11-03T11:30:00Z"
)

// ownEvent encodes one of this context's events through the shared envelope
// builder (the one the outbox encoder uses), on the analytics stream.
func ownEvent(t *testing.T, entity, name, subject string, data map[string]any) []byte {
	t.Helper()
	b, err := cloudevents.New(cloudevents.Spec{ID: "evt-" + name, Entity: entity, EventName: name, Subject: subject,
		Time: eventTime, Stream: cloudevents.StreamAnalytics, Version: 1, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func analyticsConsumer(p report.Projection, dlq DeadLetterWriter, logger *slog.Logger) *AnalyticsConsumer {
	if logger == nil {
		logger = quietLogger()
	}
	return &AnalyticsConsumer{Projection: p, DLQ: dlq, Topic: OwnAnalyticsTopic, DLQTopic: AnalyticsDLQTopic, Logger: logger}
}

func TestAnalyticsConsumerProjectsTheFiveTypes(t *testing.T) {
	base := report.Event{At: eventTime, AsrsID: "ASRS1", OccurredAt: businessAt}
	cases := []struct {
		entity, name, subject string
		data                  map[string]any
		want                  func(e report.Event) report.Event
	}{
		{entityStorageJob, "ContainerStored", "sj-1", map[string]any{"storage_job_id": "sj-1", "asrs_id": "ASRS1", "container_id": "C-1", "port_id": "IN1",
			"reference": "ref-1", "stored_at": businessRFC, "plc_timestamp": "2026-11-03T12:55:00Z"},
			func(e report.Event) report.Event {
				e.Kind, e.JobID, e.ContainerID, e.PortID = report.KindContainerStored, "sj-1", "C-1", "IN1"
				return e
			}},
		{entityStorageJob, "ContainerPresentedAtPort", "sj-2", map[string]any{"storage_job_id": "sj-2", "asrs_id": "ASRS1", "container_id": "C-2", "port_id": "OUT1",
			"scan_result": "MISMATCH", "scanned_container_id": "C-9", "presented_at": businessRFC},
			func(e report.Event) report.Event {
				e.Kind, e.JobID, e.ContainerID, e.PortID, e.ScanResult = report.KindContainerPresented, "sj-2", "C-2", "OUT1", "MISMATCH"
				return e
			}},
		{entityStorageJob, "StorageJobFailed", "sj-3", map[string]any{"storage_job_id": "sj-3", "asrs_id": "ASRS1", "job_kind": "RETRIEVE", "container_id": "C-3",
			"port_id": "OUT1", "reason": "EQUIPMENT_FAULT", "plc_reason": "POSITION_BLOCKED", "failed_at": businessRFC},
			func(e report.Event) report.Event {
				e.Kind, e.JobID, e.ContainerID, e.PortID, e.JobKind, e.Reason, e.PLCReason = report.KindJobFailed, "sj-3", "C-3", "OUT1", "RETRIEVE", "EQUIPMENT_FAULT", "POSITION_BLOCKED"
				return e
			}},
		{entityEquipmentUnit, "EquipmentStateChanged", "ASRS1/A1", map[string]any{"asrs_id": "ASRS1", "unit_id": "A1", "aisle": 2, "state": "HELD",
			"previous_state": "EXECUTE", "changed_at": businessRFC},
			func(e report.Event) report.Event {
				e.Kind, e.UnitID, e.Aisle, e.State, e.PreviousState = report.KindUnitState, "A1", 2, "HELD", "EXECUTE"
				return e
			}},
		{entityAsrs, "AsrsCapacityChanged", "ASRS1", map[string]any{"asrs_id": "ASRS1", "units_total": 4, "units_available": 3, "positions_total": 100,
			"positions_free": 40, "open_jobs": 2, "measured_at": businessRFC},
			func(e report.Event) report.Event {
				e.Kind, e.UnitsTotal, e.UnitsAvailable, e.OpenJobs = report.KindCapacity, 4, 3, 2
				return e
			}},
		{entityPositionBlock, "StoragePositionBlocked", "blk-1", map[string]any{"block_id": "blk-1", "asrs_id": "ASRS1", "storage_job_id": "sj-4",
			"reason": "POSITION_OCCUPIED", "blocked_at": businessRFC},
			func(e report.Event) report.Event {
				e.Kind, e.BlockID, e.JobID, e.Reason = report.KindPositionBlocked, "blk-1", "sj-4", "POSITION_OCCUPIED"
				return e
			}},
		{entityPositionBlock, "StoragePositionUnblocked", "blk-1", map[string]any{"block_id": "blk-1", "asrs_id": "ASRS1",
			"unblocked_at": businessRFC, "unblocked_by": "operator 7 (free text, never projected)"},
			func(e report.Event) report.Event {
				e.Kind, e.BlockID = report.KindPositionUnblocked, "blk-1"
				return e
			}},
	}
	for _, c := range cases {
		p, dlq := &fakeProjection{}, &runDLQ{}
		err := analyticsConsumer(p, dlq, nil).HandleMessage(context.Background(),
			kafkago.Message{Value: ownEvent(t, c.entity, c.name, c.subject, c.data)})
		if err != nil || len(dlq.msgs) != 0 || len(p.events) != 1 {
			t.Fatalf("%s: err=%v dlq=%d applied=%d", c.name, err, len(dlq.msgs), len(p.events))
		}
		want := c.want(base)
		want.EventID = "evt-" + c.name
		if !reflect.DeepEqual(p.events[0], want) {
			t.Errorf("%s projected %+v\nwant %+v", c.name, p.events[0], want)
		}
	}
}

// The projected event carries no free text, whatever the payload holds: the
// free-form reference, the scanned container id and the PLC timestamp are never
// read into it.
func TestAnalyticsConsumerProjectsNoFreeText(t *testing.T) {
	p := &fakeProjection{}
	c := analyticsConsumer(p, &runDLQ{}, nil)
	msgs := [][]byte{
		ownEvent(t, entityStorageJob, "ContainerStored", "sj-1", map[string]any{"storage_job_id": "sj-1", "asrs_id": "A", "container_id": "C", "port_id": "P",
			"reference": "reference-secret", "stored_at": businessRFC, "plc_timestamp": "plc-secret"}),
		ownEvent(t, entityStorageJob, "ContainerPresentedAtPort", "sj-2", map[string]any{"storage_job_id": "sj-2", "asrs_id": "A", "container_id": "C", "port_id": "P",
			"scan_result": "READ", "reference": "reference-secret", "scanned_container_id": "scanned-secret", "presented_at": businessRFC}),
		ownEvent(t, entityStorageJob, "StorageJobFailed", "sj-3", map[string]any{"storage_job_id": "sj-3", "asrs_id": "A", "job_kind": "STORE", "container_id": "C",
			"port_id": "P", "reason": "CANCELLED", "reference": "reference-secret", "failed_at": businessRFC}),
	}
	for _, m := range msgs {
		if err := c.HandleMessage(context.Background(), kafkago.Message{Value: m}); err != nil {
			t.Fatal(err)
		}
	}
	if len(p.events) != 3 {
		t.Fatalf("applied = %d", len(p.events))
	}
	if dump := fmt.Sprintf("%+v", p.events); strings.Contains(dump, "secret") {
		t.Fatalf("a projected event leaks payload content: %s", dump)
	}
}

func TestAnalyticsConsumerDeadLettersPoisonOnce(t *testing.T) {
	stored := func(mut func(d map[string]any)) func(t *testing.T) []byte {
		return func(t *testing.T) []byte {
			d := map[string]any{"storage_job_id": "sj-1", "asrs_id": "A", "container_id": "C", "port_id": "P", "stored_at": businessRFC}
			mut(d)
			return ownEvent(t, entityStorageJob, "ContainerStored", "sj-1", d)
		}
	}
	cases := []struct {
		name string
		msg  func(t *testing.T) []byte
		errs []error
	}{
		{"undecodable timestamp", stored(func(d map[string]any) { d["stored_at"] = "yesterday" }), nil},
		{"subject is not the job", func(t *testing.T) []byte {
			return ownEvent(t, entityStorageJob, "ContainerStored", "sj-9", map[string]any{"storage_job_id": "sj-1", "asrs_id": "A", "container_id": "C", "port_id": "P", "stored_at": businessRFC})
		}, nil},
		{"no job id", stored(func(d map[string]any) { delete(d, "storage_job_id") }), nil},
		{"no asrs id", stored(func(d map[string]any) { delete(d, "asrs_id") }), nil},
		{"no port", stored(func(d map[string]any) { delete(d, "port_id") }), nil},
		{"no business instant", stored(func(d map[string]any) { delete(d, "stored_at") }), nil},
		{"a unit state under the wrong subject", func(t *testing.T) []byte {
			return ownEvent(t, entityEquipmentUnit, "EquipmentStateChanged", "A1", map[string]any{"asrs_id": "A", "unit_id": "A1", "state": "HELD", "changed_at": businessRFC})
		}, nil},
		{"a capacity fact for another subject", func(t *testing.T) []byte {
			return ownEvent(t, entityAsrs, "AsrsCapacityChanged", "B", map[string]any{"asrs_id": "A", "units_total": 1, "units_available": 1, "measured_at": businessRFC})
		}, nil},
		{"more units available than total", func(t *testing.T) []byte {
			return ownEvent(t, entityAsrs, "AsrsCapacityChanged", "A", map[string]any{"asrs_id": "A", "units_total": 1, "units_available": 2, "measured_at": businessRFC})
		}, nil},
		{"the store rejects it", stored(func(map[string]any) {}), []error{fmt.Errorf("%w: check violation", report.ErrRejected)}},
	}
	for _, c := range cases {
		p, dlq := &fakeProjection{errs: c.errs}, &runDLQ{}
		value := c.msg(t)
		msg := kafkago.Message{Topic: OwnAnalyticsTopic, Partition: 2, Offset: 7, Key: []byte("sj-1"), Value: value}
		if err := analyticsConsumer(p, dlq, nil).HandleMessage(context.Background(), msg); err != nil {
			t.Fatalf("%s: poison must be dead-lettered and committed past, got %v", c.name, err)
		}
		if len(dlq.msgs) != 1 || len(p.events) != 0 {
			t.Fatalf("%s: dlq=%d applied=%d, want exactly one dead letter", c.name, len(dlq.msgs), len(p.events))
		}
		d := dlq.msgs[0]
		if d.Topic != AnalyticsDLQTopic || !bytes.Equal(d.Value, value) || string(d.Key) != "sj-1" || dlqHeader(d, "x-dlq-source-topic") != OwnAnalyticsTopic {
			t.Errorf("%s: dead letter = topic %s key %s headers %v", c.name, d.Topic, d.Key, d.Headers)
		}
		if dlqHeader(d, "x-dlq-error") == "" {
			t.Errorf("%s: the dead letter must carry the cause", c.name)
		}
	}
}

func dlqHeader(m kafkago.Message, key string) string {
	for _, h := range m.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func storedMsg(t *testing.T) kafkago.Message {
	return kafkago.Message{Value: ownEvent(t, entityStorageJob, "ContainerStored", "sj-1",
		map[string]any{"storage_job_id": "sj-1", "asrs_id": "A", "container_id": "C", "port_id": "P", "stored_at": businessRFC})}
}

func TestAnalyticsConsumerTransientFailureIsReturnedNotDeadLettered(t *testing.T) {
	p, dlq := &fakeProjection{errs: []error{errors.New("connection refused")}}, &runDLQ{}
	if err := analyticsConsumer(p, dlq, nil).HandleMessage(context.Background(), storedMsg(t)); err == nil {
		t.Fatal("a transient failure must be returned for the loop to retry")
	}
	if len(dlq.msgs) != 0 {
		t.Fatal("a transient failure must never be dead-lettered")
	}
}

// failingDLQ refuses every write.
type failingDLQ struct{}

func (failingDLQ) WriteMessages(context.Context, ...kafkago.Message) error {
	return errors.New("broker down")
}
func (failingDLQ) Close() error { return nil }

func TestAnalyticsConsumerFailedDeadLetterIsRetried(t *testing.T) {
	msg := kafkago.Message{Value: ownEvent(t, entityStorageJob, "ContainerStored", "sj-9", map[string]any{"storage_job_id": "sj-1", "stored_at": businessRFC})}
	err := analyticsConsumer(&fakeProjection{}, failingDLQ{}, nil).HandleMessage(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), AnalyticsDLQTopic) {
		t.Fatalf("a failed dead-letter write must be returned (so the message is retried), got %v", err)
	}
}

func TestAnalyticsConsumerRunRetriesTransientFailuresForever(t *testing.T) {
	down := errors.New("down")
	p, dlq := &fakeProjection{errs: []error{down, down, down, down, down, down, nil}}, &runDLQ{}
	c := analyticsConsumer(p, dlq, nil)
	rec := &loopRecorder{}
	c.Reader = &scriptedReader{rec: rec, msgs: []kafkago.Message{func() kafkago.Message { m := storedMsg(t); m.Offset = 1; return m }()}}
	var sleeps []time.Duration
	c.Retry = RetryPolicy{Initial: time.Millisecond, Max: 4 * time.Millisecond}
	c.sleep = func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	waitFor(t, rec, "commit:1", "the message is committed once the projection succeeds")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if len(p.events) != 1 || len(dlq.msgs) != 0 {
		t.Fatalf("applied=%d dlq=%d: six transient failures must be retried, never dead-lettered", len(p.events), len(dlq.msgs))
	}
	want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond}
	if !reflect.DeepEqual(sleeps, want) {
		t.Fatalf("backoff = %v, want the capped sequence %v", sleeps, want)
	}
}
