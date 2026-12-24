package kafka

import (
	"context"
	"errors"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

const publisherTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

// tracedProcess runs one message with the given headers through processTraced
// and returns the span context the handler saw and the ended spans.
func tracedProcess(t *testing.T, topic string, msg kafkago.Message, failWith error) (trace.SpanContext, []sdktrace.ReadOnlySpan) {
	t.Helper()
	tp, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() { otel.SetTracerProvider(tp); otel.SetTextMapPropagator(prop) })
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	var seen trace.SpanContext
	err := processTraced(context.Background(), topic, msg, func(ctx context.Context) error {
		seen = trace.SpanContextFromContext(ctx)
		return failWith
	})
	if !errors.Is(err, failWith) {
		t.Fatalf("processTraced = %v, want the handler's outcome %v", err, failWith)
	}
	return seen, recorder.Ended()
}

// The consumer span is a consumer-kind span named "<topic> process" whose
// parent is the publisher's span carried in traceparent, and the handler runs
// inside it.
func TestConsumerSpanIsParentedToThePublisherTrace(t *testing.T) {
	msg := kafkago.Message{Topic: "t", Headers: []kafkago.Header{
		{Key: "content-type", Value: []byte("application/cloudevents+json; charset=UTF-8")},
		{Key: "traceparent", Value: []byte(publisherTraceparent)},
	}}
	seen, spans := tracedProcess(t, "fallback", msg, nil)
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	span := spans[0]
	if span.SpanKind() != trace.SpanKindConsumer || span.Name() != "t process" {
		t.Errorf("span = %v %q, want consumer \"t process\"", span.SpanKind(), span.Name())
	}
	if got := span.SpanContext().TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("trace id = %s, want the publisher's", got)
	}
	if got := span.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("parent span id = %s, want the publish span's", got)
	}
	if seen.SpanID() != span.SpanContext().SpanID() {
		t.Errorf("handler ran under span %s, want the consumer span %s", seen.SpanID(), span.SpanContext().SpanID())
	}
}

func TestConsumerWithoutTraceHeadersStartsANewTraceNamedByTheFallbackTopic(t *testing.T) {
	_, spans := tracedProcess(t, "fallback", kafkago.Message{}, nil)
	if len(spans) != 1 || spans[0].Parent().IsValid() || spans[0].Name() != "fallback process" {
		t.Fatalf("spans = %v, want one new-trace span named \"fallback process\"", spans)
	}
}

func TestConsumerSpanRecordsAHandlerFailure(t *testing.T) {
	_, spans := tracedProcess(t, "t", kafkago.Message{}, errors.New("boom"))
	if len(spans) != 1 || spans[0].Status().Code != codes.Error {
		t.Fatalf("spans = %v, want an errored consumer span", spans)
	}
}
