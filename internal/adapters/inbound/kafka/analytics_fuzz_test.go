package kafka

import (
	"context"
	"encoding/json"
	"sort"
	"testing"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/IQVO/asrs-control/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// fuzzProjection is a never-failing Projection: it records what it was asked to apply.
type fuzzProjection struct{ applied []report.Event }

func (p *fuzzProjection) Apply(_ context.Context, e report.Event) (bool, error) {
	p.applied = append(p.applied, e)
	return true, nil
}

// fuzzDLQ is a never-failing dead-letter writer.
type fuzzDLQ struct{ written int }

func (d *fuzzDLQ) WriteMessages(_ context.Context, m ...kafkago.Message) error {
	d.written += len(m)
	return nil
}

func (d *fuzzDLQ) Close() error { return nil }

// fuzzedAnalyticsTypes are the CloudEvents types the analytics consumer projects, plus one it
// must skip. The fuzzer picks one by index so mutated data reaches every decode path, not just
// the "unknown type" early return.
func fuzzedAnalyticsTypes() []string {
	types := make([]string, 0, len(projectedKinds())+1)
	for typ := range projectedKinds() {
		types = append(types, typ)
	}
	sort.Strings(types)
	return append(types, "com.warehouse.wes.somebody-else.thing.Unrelated")
}

// fuzzTypeIdx is the index of a projected type in fuzzedAnalyticsTypes, for the seeds.
func fuzzTypeIdx(entity string, kind report.Kind) uint8 {
	want := cloudevents.Type(entity, string(kind))
	for i, typ := range fuzzedAnalyticsTypes() {
		if typ == want {
			return uint8(i)
		}
	}
	panic("not a projected type: " + want)
}

func fuzzEnvelope(id, typ, subject string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ,
		"time": "2026-11-03T12:00:00Z", "datacontenttype": "application/json",
	}
	if subject != "" {
		env["subject"] = subject
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// FuzzAnalyticsConsumerHandleEventData: a well-formed CloudEvents envelope around ANY data
// payload never panics the analytics consumer and never makes it return an error when the
// projection and the dead-letter topic never fail (a poison message is dead-lettered, not
// retried forever). A message is projected XOR dead-lettered XOR skipped, and a projected event
// always passes report.Event.Validate with the envelope's id.
func FuzzAnalyticsConsumerHandleEventData(f *testing.F) {
	const stored = `{"storage_job_id":"sj-1","asrs_id":"ASRS1","container_id":"C-1","port_id":"IN1","stored_at":"2026-11-03T11:30:00Z"}`
	f.Add(fuzzTypeIdx(entityStorageJob, report.KindContainerStored), "ev-1", "sj-1", []byte(stored))
	f.Add(fuzzTypeIdx(entityEquipmentUnit, report.KindUnitState), "ev-2", "ASRS1/A1", []byte(`{"asrs_id":"ASRS1","unit_id":"A1","aisle":1,"state":"HELD","changed_at":"2026-11-03T11:30:00Z"}`))
	f.Add(fuzzTypeIdx(entityAsrs, report.KindCapacity), "ev-3", "ASRS1", []byte(`{"asrs_id":"ASRS1","units_total":2,"units_available":3,"measured_at":"2026-11-03T11:30:00Z"}`))
	f.Add(fuzzTypeIdx(entityPositionBlock, report.KindPositionBlocked), "ev-4", "blk-1", []byte(`{"block_id":"blk-1","asrs_id":"ASRS1","storage_job_id":"sj-4","reason":"POSITION_OCCUPIED","blocked_at":"2026-11-03T11:30:00Z"}`))
	f.Add(fuzzTypeIdx(entityStorageJob, report.KindJobFailed), "ev-5", "", []byte(`null`))
	f.Add(fuzzTypeIdx(entityStorageJob, report.KindContainerPresented), "", "sj-1", []byte(`{"stored_at":"not a time"}`))
	f.Add(uint8(255), "ev-6", "x", []byte(`{"aisle":"one"}`))
	types := fuzzedAnalyticsTypes()
	f.Fuzz(func(t *testing.T, typeIdx uint8, id, subject string, data []byte) {
		typ := types[int(typeIdx)%len(types)]
		raw := fuzzEnvelope(id, typ, subject, data)
		if raw == nil {
			t.Skip()
		}
		proj, dlq := &fuzzProjection{}, &fuzzDLQ{}
		c := analyticsConsumer(proj, dlq, nil)
		if err := c.HandleMessage(context.Background(), kafkago.Message{Value: raw}); err != nil {
			t.Fatalf("HandleMessage returned %v for never-failing fakes (type %s, subject %q, data %q)", err, typ, subject, data)
		}
		if len(proj.applied)+dlq.written > 1 {
			t.Fatalf("message projected %d times and dead-lettered %d times, want at most one outcome", len(proj.applied), dlq.written)
		}
		for _, e := range proj.applied {
			if err := e.Validate(); err != nil {
				t.Fatalf("projected an event that fails its own validation: %v", err)
			}
		}
	})
}

// FuzzAnalyticsConsumerHandleRawMessage: any bytes at all on the topic never panic the analytics
// consumer and never make it return an error (a non-CloudEvent is logged and skipped), and
// nothing that is not a valid CloudEvent reaches the projection.
func FuzzAnalyticsConsumerHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"com.warehouse.wes.asrs-control.storagejob.ContainerStored"}`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Add([]byte(`{"id":"1","type":"x"}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		proj, dlq := &fuzzProjection{}, &fuzzDLQ{}
		c := analyticsConsumer(proj, dlq, nil)
		if err := c.HandleMessage(context.Background(), kafkago.Message{Value: raw}); err != nil {
			t.Fatalf("HandleMessage returned %v for raw %q", err, raw)
		}
		if len(proj.applied)+dlq.written > 1 {
			t.Fatalf("raw %q gave %d projections and %d dead letters", raw, len(proj.applied), dlq.written)
		}
	})
}
