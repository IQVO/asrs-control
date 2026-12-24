//go:build integration

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	inboundkafka "github.com/IQVO/asrs-control/internal/adapters/inbound/kafka"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/analyticsstore"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/events"
	"github.com/IQVO/asrs-control/internal/application/outbox"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
	"github.com/IQVO/asrs-control/internal/testing/kafkatest"
	"github.com/IQVO/asrs-control/internal/testing/pgtest"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

type capture struct{ msgs []outbox.Message }

func (c *capture) Insert(_ context.Context, msgs ...outbox.Message) error {
	c.msgs = append(c.msgs, msgs...)
	return nil
}

// The real entry point: env -> embedded analytical migrations on an EMPTY
// database -> /readyz -> the consumer projects an event the real outbox encoder
// wrote to the real analytics topic -> a cancelled context drains to a clean exit.
func TestProjectorBootsMigratesProjectsAndStopsCleanly(t *testing.T) {
	url := pgtest.EmptyURL(t)
	brokers := kafkatest.Brokers(t)
	kafkatest.CreateTopic(t, inboundkafka.OwnAnalyticsTopic)
	var out capture
	sink := events.NewSink(&out, func() string { return "evt-itest-1" })
	stored := storagejob.ContainerStored{JobID: "sj-projector-1", AsrsID: "ASRS1", ContainerID: "C-1", PortID: "IN1", Reference: "ref", At: time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)}
	if err := sink.Append(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	w := &kafkago.Writer{Addr: kafkago.TCP(brokers...), RequiredAcks: kafkago.RequireAll}
	defer func() { _ = w.Close() }()
	for _, m := range out.msgs {
		if m.Topic != events.TopicAnalytics {
			continue
		}
		if err := w.WriteMessages(context.Background(), kafkago.Message{Topic: m.Topic, Key: m.Key, Value: m.Value}); err != nil {
			t.Fatal(err)
		}
	}

	addr := freeAddr(t)
	env := map[string]string{"ANALYTICS_DATABASE_URL": url, "KAFKA_BROKERS": brokers[0], "ADMIN_ADDR": addr, "LOG_LEVEL": "error",
		"ANALYTICS_CONSUMER_GROUP": fmt.Sprintf("asrs-projector-itest-%d", time.Now().UnixNano())}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, func(k string) string { return env[k] }) }()
	t.Cleanup(cancel)

	waitUntil(t, "/readyz 200", func() bool {
		resp, err := http.Get("http://" + addr + "/readyz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	pool, err := analyticsstore.NewPool(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	waitUntil(t, "the ContainerStored projected", func() bool {
		var n int
		err := pool.QueryRow(context.Background(), `SELECT count(*) FROM store_facts WHERE storage_job_id = 'sj-projector-1' AND port_id = 'IN1'`).Scan(&n)
		return err == nil && n == 1
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("a cancelled projector must drain cleanly, got %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the projector did not stop")
	}
}
