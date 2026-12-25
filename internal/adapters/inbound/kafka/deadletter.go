// Dead-letter handling of the analytics consumer: ONLY a deterministic poison
// message (a payload that can never be projected) is published to the
// analytics dead-letter topic with x-dlq-* headers; a TRANSIENT failure is
// retried forever and never dead-lettered, because a database outage must not
// become silently missing analytics.
package kafka

import (
	"context"
	"errors"
	"strconv"
	"time"

	kafkago "github.com/segmentio/kafka-go"
)

// DeadLetterWriter is the subset of *kafkago.Writer a dead-lettering
// consumer needs, so unit tests never need a broker.
type DeadLetterWriter interface {
	WriteMessages(ctx context.Context, msgs ...kafkago.Message) error
	Close() error
}

// Bounded retry while an auto-created DLQ topic has no leader yet.
const (
	dlqTopicReadyAttempts = 40
	dlqTopicReadyBackoff  = 250 * time.Millisecond
)

// writeDLQ publishes msg, retrying (bounded) while the auto-created DLQ topic
// has no leader yet. Any other error, or exhausting the budget, is returned.
func writeDLQ(ctx context.Context, w DeadLetterWriter, msg kafkago.Message) error {
	var err error
	for attempt := 0; attempt < dlqTopicReadyAttempts; attempt++ {
		if err = w.WriteMessages(ctx, msg); err == nil || !isTopicNotReady(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(dlqTopicReadyBackoff):
		}
	}
	return err
}

// isTopicNotReady reports whether err only says the topic (or its leader)
// does not exist yet: the transient state right after auto-creation.
func isTopicNotReady(err error) bool {
	var werrs kafkago.WriteErrors
	if errors.As(err, &werrs) {
		for _, e := range werrs {
			if e != nil && !isTopicNotReady(e) {
				return false
			}
		}
		return werrs.Count() > 0
	}
	return errors.Is(err, kafkago.UnknownTopicOrPartition) || errors.Is(err, kafkago.LeaderNotAvailable)
}

// dlqWriteTimeout bounds one dead-letter write and its response read (the fleet value).
const dlqWriteTimeout = 10 * time.Second

// newDLQWriter builds the dead-letter writer of the analytics Kafka
// consumer. It follows the SAME sync-writer settings as this service's
// outbox relay (outbound/kafka.Sink): a Hash balancer on the message
// key (so one key's dead-lettered messages land on one partition,
// preserving relative order for that key), RequireAll acks,
// AllowAutoTopicCreation (the DLQ topic has never been written to before
// the first poison message) and a short BatchTimeout so a lone synchronous
// write is not held for kafka-go's 1s default.
//
// The writer has NO fixed Topic: publishDeadLetter names "<topic>.dlq" on
// every message, and kafka-go refuses a message whose Topic is set when the
// Writer's is too ("Topic must not be specified for both Writer and
// Message"), which retried the dead-letter publish forever and wedged the
// partition (found by an integration test in a sibling service).
func newDLQWriter(brokers []string) DeadLetterWriter {
	return &kafkago.Writer{
		Addr:                   kafkago.TCP(brokers...),
		Balancer:               &kafkago.Hash{},
		RequiredAcks:           kafkago.RequireAll,
		BatchTimeout:           10 * time.Millisecond,
		AllowAutoTopicCreation: true,
		// A half-open broker connection must fail the dead-letter write (the loop retries it), never block it
		// forever (TestKafkaWritersSetTimeouts).
		WriteTimeout: dlqWriteTimeout,
		ReadTimeout:  dlqWriteTimeout,
	}
}

// publishDeadLetter publishes msg (its original key/value/headers, plus
// x-dlq-source-topic/x-dlq-error/x-dlq-failed-at context) to dlqTopic via
// w, retrying while the auto-created topic has no leader yet (writeDLQ,
// shared with AnalyticsConsumer). The source topic/partition/offset are
// taken from msg itself, so callers never need to pass them separately.
func publishDeadLetter(ctx context.Context, w DeadLetterWriter, dlqTopic string, msg kafkago.Message, cause error) error {
	headers := append([]kafkago.Header{}, msg.Headers...)
	headers = append(headers,
		kafkago.Header{Key: "x-dlq-source-topic", Value: []byte(msg.Topic)},
		kafkago.Header{Key: "x-dlq-source-partition", Value: []byte(strconv.Itoa(msg.Partition))},
		kafkago.Header{Key: "x-dlq-source-offset", Value: []byte(strconv.FormatInt(msg.Offset, 10))},
		kafkago.Header{Key: "x-dlq-error", Value: []byte(cause.Error())},
		kafkago.Header{Key: "x-dlq-failed-at", Value: []byte(time.Now().UTC().Format(time.RFC3339))},
	)
	ctx, span := startDeadLetter(ctx, dlqTopic, &headers)
	defer span.End()
	err := writeDLQ(ctx, w, kafkago.Message{Topic: dlqTopic, Key: msg.Key, Value: msg.Value, Headers: headers})
	if err != nil {
		failSpan(span, err)
	}
	return err
}
