//go:build integration

package kafka_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"github.com/testcontainers/testcontainers-go"
	tckafka "github.com/testcontainers/testcontainers-go/modules/kafka"

	inboundkafka "github.com/IQVO/asrs-control/internal/adapters/inbound/kafka"
	"github.com/IQVO/asrs-control/internal/adapters/kafka/cloudevents"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// A consumer group that joins while its topic does not exist yet must pick the
// topic up once it appears, without a restart (ADR 0008). The consumer starts
// BEFORE the topic exists; the topic and one valid event appear afterwards; the
// projection must converge.
//
// The broker here has topic auto-creation DISABLED and the group coordinator
// is bootstrapped BEFORE the consumer starts. Both matter:
//
//   - On an auto-creating broker the consumer's own offset/metadata round trips
//     create the topic, so the missing-topic window never exists.
//   - On a fresh cluster the FIRST group join fails for several seconds with
//     "Group Coordinator Not Available" while the internal offsets topic
//     bootstraps; a topic appearing inside that window beats the first
//     SUCCESSFUL join and masks the defect. Bootstrapping the coordinator with a
//     throwaway group makes the consumer's join succeed immediately, while its
//     topic is still missing: kafka-go's leader then assigns no partitions and,
//     with WatchPartitionChanges off, nothing rebalances when the topic comes
//     into being.

// applied counts the events the projection received.
type applied struct{ n atomic.Int32 }

func (a *applied) Apply(context.Context, report.Event) (bool, error) {
	a.n.Add(1)
	return true, nil
}

// startBrokerNoAutoCreate starts a broker private to this test with
// auto.create.topics.enable=false.
func startBrokerNoAutoCreate(ctx context.Context, t *testing.T) []string {
	t.Helper()
	container, err := tckafka.Run(ctx, "confluentinc/confluent-local:7.6.1",
		tckafka.WithClusterID(fmt.Sprintf("asrs-topic-wait-itest-%d", time.Now().UnixNano())),
		testcontainers.WithEnv(map[string]string{"KAFKA_AUTO_CREATE_TOPICS_ENABLE": "false"}),
	)
	if err != nil {
		t.Fatalf("start Kafka container: %v", err)
	}
	t.Cleanup(func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			t.Errorf("terminate Kafka container: %v", err)
		}
	})
	brokers, err := container.Brokers(ctx)
	if err != nil {
		t.Fatalf("resolve Kafka brokers: %v", err)
	}
	// "localhost" once hung forever inside the resolver in this fleet's CI;
	// an IP literal skips it.
	for i, b := range brokers {
		if host, port, err := net.SplitHostPort(b); err == nil && (host == "localhost" || host == "") {
			brokers[i] = net.JoinHostPort("127.0.0.1", port)
		}
	}
	return brokers
}

// createTopic creates a one-partition topic and waits for its leader.
func createTopic(t *testing.T, brokers []string, topic string) {
	t.Helper()
	conn, err := kafkago.Dial("tcp", brokers[0])
	if err != nil {
		t.Fatalf("dial broker: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.CreateTopics(kafkago.TopicConfig{Topic: topic, NumPartitions: 1, ReplicationFactor: 1}); err != nil {
		t.Fatalf("create topic %s: %v", topic, err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if parts, err := conn.ReadPartitions(topic); err == nil && len(parts) == 1 && parts[0].Leader.ID != 0 {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("topic %s never got a leader", topic)
}

// bootstrapGroupCoordinator joins a throwaway group on a throwaway topic and
// commits one offset, so the cluster's group coordinator is fully up before the
// consumer under test starts (see the file comment).
func bootstrapGroupCoordinator(ctx context.Context, t *testing.T, brokers []string) {
	t.Helper()
	topic := fmt.Sprintf("bootstrap.itest-%d", time.Now().UnixNano())
	createTopic(t, brokers, topic)
	publishOne(ctx, t, brokers, topic, []byte("bootstrap"))
	r := kafkago.NewReader(kafkago.ReaderConfig{Brokers: brokers, Topic: topic, GroupID: topic + "-group", StartOffset: kafkago.FirstOffset})
	defer func() { _ = r.Close() }()
	m, err := r.FetchMessage(ctx)
	if err != nil {
		t.Fatalf("bootstrap reader: %v", err)
	}
	if err := r.CommitMessages(ctx, m); err != nil {
		t.Fatalf("bootstrap commit: %v", err)
	}
}

func publishOne(ctx context.Context, t *testing.T, brokers []string, topic string, value []byte) {
	t.Helper()
	w := &kafkago.Writer{RequiredAcks: kafkago.RequireOne, Addr: kafkago.TCP(brokers...), Topic: topic}
	defer func() { _ = w.Close() }()
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		if err = w.WriteMessages(ctx, kafkago.Message{Key: []byte("k"), Value: value}); err == nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("publish to %s: %v", topic, err)
}

func containerStoredEvent(t *testing.T) []byte {
	t.Helper()
	b, err := cloudevents.New(cloudevents.Spec{ID: "evt-late-1", Entity: "storagejob", EventName: "ContainerStored", Subject: "sj-late",
		Time: time.Now().UTC(), Stream: cloudevents.StreamAnalytics, Version: 1,
		Data: map[string]any{"storage_job_id": "sj-late", "asrs_id": "ASRS1", "container_id": "C-1", "port_id": "IN1",
			"reference": "ref-1", "stored_at": time.Now().UTC().Format(time.RFC3339), "plc_timestamp": "2026-11-03T12:55:00Z"}})
	if err != nil {
		t.Fatalf("build cloudevent: %v", err)
	}
	return b
}

// TestAnalyticsConsumerPicksUpTopicCreatedAfterStart is the red-first evidence
// for the topic-existence wait (ADR 0008): on a fresh cluster before the first
// asrs-control event, warehouse.asrs-control.analytics does not exist yet, and
// kafka-go's reader joined against the missing topic and stayed silent.
func TestAnalyticsConsumerPicksUpTopicCreatedAfterStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	brokers := startBrokerNoAutoCreate(ctx, t)
	bootstrapGroupCoordinator(ctx, t, brokers)

	// No createTopic here on purpose: the topic must NOT exist when the
	// consumer starts.
	topic := fmt.Sprintf("asrs.late.analytics-%d", time.Now().UnixNano())
	proj := &applied{}
	consumer := inboundkafka.NewAnalyticsConsumer(brokers, topic, topic+".dlq", topic+"-group", proj, slog.New(slog.NewTextHandler(io.Discard, nil)))
	runCtx, stop := context.WithCancel(ctx)
	runDone := make(chan error, 1)
	go func() { runDone <- consumer.Run(runCtx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-runDone:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("Run after cancellation = %v, want nil or context.Canceled", err)
			}
		case <-time.After(15 * time.Second):
			t.Error("consumer did not stop after cancellation")
		}
		_ = consumer.Close()
	})

	// Leave the consumer alone against the missing topic: the group join
	// succeeds (the coordinator is up) and assigns nothing.
	time.Sleep(3 * time.Second)

	createTopic(t, brokers, topic)
	publishOne(ctx, t, brokers, topic, containerStoredEvent(t))

	deadline := time.Now().Add(60 * time.Second)
	for proj.n.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the consumer picked the topic up after it appeared: not reached within 60s")
		}
		time.Sleep(200 * time.Millisecond)
	}
}
