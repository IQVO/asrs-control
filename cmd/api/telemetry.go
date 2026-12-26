package main

import (
	"context"
	"io"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/IQVO/asrs-control/internal/adapters/mqtt"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/telemetry"
	"github.com/IQVO/asrs-control/internal/application/ports"
	"github.com/IQVO/asrs-control/internal/errdesc"
)

// telemetryFlushTimeout bounds the final export attempt, so an unreachable Collector cannot
// stretch a shutdown past what the orchestrator waits for.
const telemetryFlushTimeout = 5 * time.Second

// startTelemetry brings OpenTelemetry up (ADR 0004) and returns the flush to defer. Export is
// non-blocking: an unreachable Collector costs telemetry, never availability. With no OTLP
// endpoint nothing is installed and the flush does nothing. A failed flush is logged, never
// returned, so a clean shutdown never looks like a crash. It must run before wire builds the
// router: otelchimetric binds the global MeterProvider at construction.
func startTelemetry(log *slog.Logger, cfg config) (func(), error) {
	shutdown, err := telemetry.Setup(context.Background(), cfg.ServiceName, cfg.ServiceVersion, cfg.OTLPEndpoint)
	if err != nil {
		return nil, err
	}
	if cfg.OTLPEndpoint == "" {
		log.Info("telemetry disabled: OTEL_EXPORTER_OTLP_ENDPOINT is not set", "service_name", cfg.ServiceName)
	} else {
		log.Info("telemetry configured", "service_name", cfg.ServiceName, "otlp_endpoint", cfg.OTLPEndpoint)
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetryFlushTimeout)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			log.Warn("telemetry flush failed on shutdown", "error", errdesc.Describe(err))
		}
	}, nil
}

// newMetrics registers asrs-control's instruments on the global MeterProvider. A registration
// error (a programming error) is non-fatal: the service then runs without them (nil records
// nothing), never without its job handling.
func newMetrics(log *slog.Logger) *telemetry.Metrics {
	m, err := telemetry.NewMetrics(otel.GetMeterProvider())
	if err != nil {
		log.Warn("asrs-control metrics unavailable", "error", errdesc.Describe(err))
		return nil
	}
	return m
}

// jobMetrics and retransmitCounter hand the instruments to the use cases and the links as
// interfaces, never as a typed nil.
func jobMetrics(m *telemetry.Metrics) ports.JobMetrics {
	if m == nil {
		return nil
	}
	return m
}

func retransmitCounter(m *telemetry.Metrics) mqtt.RetransmitCounter {
	if m == nil {
		return nil
	}
	return m
}

// observeOutbox registers the outbox backlog and lag gauges over read.
func observeOutbox(log *slog.Logger, m *telemetry.Metrics, read telemetry.OutboxBacklogReader) {
	if m == nil {
		return
	}
	if _, err := m.ObserveOutbox(read); err != nil {
		log.Warn("outbox gauges unavailable", "error", errdesc.Describe(err))
	}
}

// newLoggerTo is the JSON logger on w at level, stamping trace_id/span_id on every record
// written under a span.
func newLoggerTo(w io.Writer, level string) *slog.Logger {
	lv := slog.LevelInfo
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	}
	return slog.New(telemetry.WithTraceContext(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lv})))
}
