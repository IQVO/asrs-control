package kafka

import (
	"context"
	"errors"

	"github.com/IQVO/asrs-control/internal/errdesc"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

// consumerTracerName is the instrumentation scope of the consumer spans.
const consumerTracerName = "asrs-control/inbound/kafka"

// headerCarrier adapts a kafka-go header slice to propagation.TextMapCarrier
// for READING the W3C traceparent/tracestate the producer's outbox relay
// published, so the consumer span becomes a child of the span that enqueued the
// event. kafka-go has no OTel instrumentation of its own. It is read-only: Set
// is a no-op because a consumer never re-injects into the message it read.
type headerCarrier struct {
	headers []kafkago.Header
}

var _ propagation.TextMapCarrier = headerCarrier{}

// Get returns the value of the first header with the given key, or "".
func (c headerCarrier) Get(key string) string {
	for _, h := range c.headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

// Set is a no-op: see the type comment.
func (c headerCarrier) Set(string, string) {}

// dlqCarrier writes the trace context of a dead-letter publish over the copied source headers.
type dlqCarrier struct{ headers *[]kafkago.Header }

func (c dlqCarrier) Get(key string) string { return headerCarrier{headers: *c.headers}.Get(key) }

func (c dlqCarrier) Keys() []string { return headerCarrier{headers: *c.headers}.Keys() }

// Set replaces the header or appends it.
func (c dlqCarrier) Set(key, value string) {
	for i, h := range *c.headers {
		if h.Key == key {
			(*c.headers)[i].Value = []byte(value)
			return
		}
	}
	*c.headers = append(*c.headers, kafkago.Header{Key: key, Value: []byte(value)})
}

// startDeadLetter opens the producer span of one dead-letter publish, a child of the failed
// consume span, and replaces the source traceparent with its own.
func startDeadLetter(ctx context.Context, topic string, headers *[]kafkago.Header) (context.Context, trace.Span) {
	ctx, span := otel.Tracer(consumerTracerName).Start(ctx, topic+" publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(semconv.MessagingSystemKafka, semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationName("publish")))
	otel.GetTextMapPropagator().Inject(ctx, dlqCarrier{headers: headers})
	return ctx, span
}

// tracedError carries the consume span of a failed handling, so the run loop's log lines (written
// outside the span) get its trace_id.
type tracedError struct {
	error
	span trace.SpanContext
}

func (e tracedError) Unwrap() error { return e.error }

// errContext returns ctx bound to the consume span that produced err, if any.
func errContext(ctx context.Context, err error) context.Context {
	var traced tracedError
	if errors.As(err, &traced) {
		return trace.ContextWithSpanContext(ctx, traced.span)
	}
	return ctx
}

// failSpan marks span with a description of err that never quotes the message.
func failSpan(span trace.Span, err error) {
	reason := errdesc.Describe(err)
	span.RecordError(errors.New(reason))
	span.SetStatus(codes.Error, reason)
}

// Keys lists every header key present.
func (c headerCarrier) Keys() []string {
	keys := make([]string, 0, len(c.headers))
	for _, h := range c.headers {
		keys = append(keys, h.Key)
	}
	return keys
}

// processTraced runs handle inside a consumer span named "<topic> process",
// parented to the trace carried in the message headers (a message without them
// starts a new trace), so the use case's logs get its trace_id. A returned
// error marks the span. fallbackTopic names the span when the message carries
// no topic.
func processTraced(ctx context.Context, fallbackTopic string, msg kafkago.Message, handle func(ctx context.Context) error) error {
	topic := msg.Topic
	if topic == "" {
		topic = fallbackTopic
	}
	ctx = otel.GetTextMapPropagator().Extract(ctx, headerCarrier{headers: msg.Headers})
	ctx, span := otel.Tracer(consumerTracerName).Start(ctx, topic+" process",
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationName("process"),
		),
	)
	defer span.End()

	if err := handle(ctx); err != nil {
		failSpan(span, err)
		return tracedError{error: err, span: span.SpanContext()}
	}
	return nil
}
