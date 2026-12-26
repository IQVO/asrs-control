package kafka

import (
	"context"
	"errors"
	"strings"
	"testing"

	ce "github.com/cloudevents/sdk-go/v2/event"
	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/IQVO/asrs-control/internal/analytics/report"
)

type capturedDLQ struct{ msgs []kafkago.Message }

func (c *capturedDLQ) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	c.msgs = append(c.msgs, msgs...)
	return nil
}

func (c *capturedDLQ) Close() error { return nil }

func TestDeadLetterHasAProducerSpanAndItsTraceparent(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})

	w := &capturedDLQ{}
	src := kafkago.Message{Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(publisherTraceparent)}}}
	if err := publishDeadLetter(context.Background(), w, "t.dlq", src, errors.New("cause")); err != nil {
		t.Fatal(err)
	}
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].SpanKind() != trace.SpanKindProducer || spans[0].Name() != "t.dlq publish" {
		t.Fatalf("spans = %v", spans)
	}
	got := headerCarrier{headers: w.msgs[0].Headers}.Get("traceparent")
	if !strings.Contains(got, spans[0].SpanContext().SpanID().String()) {
		t.Errorf("traceparent = %q, want the publish span", got)
	}
}

func TestDecodeFailureNeverQuotesThePayload(t *testing.T) {
	for _, data := range []string{`{"aisle":"secret-value"}`, `{"stored_at":"secret-value"}`, `{"aisle":987654321987654321987}`} {
		evt := ce.New()
		evt.SetID("e-1")
		if err := evt.SetData(ce.ApplicationJSON, []byte(data)); err != nil {
			t.Fatal(err)
		}
		_, err := toEvent(report.KindContainerStored, evt)
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "987654") {
			t.Errorf("%s: %v", data, err)
		}
	}
}
