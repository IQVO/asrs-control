package httpobs_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/IQVO/asrs-control/internal/adapters/httpobs"
)

func TestProbesLeaveNoSpanAndNoAccessLog(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	var logs bytes.Buffer
	r := chi.NewRouter()
	httpobs.Use(r, "svc", slog.New(slog.NewJSONHandler(&logs, nil)))
	ok := func(http.ResponseWriter, *http.Request) {}
	for _, path := range []string{"/healthz", "/readyz", "/things"} {
		r.Get(path, ok)
	}
	get := func(path string) {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}

	get("/healthz")
	get("/readyz")
	if len(rec.Ended()) != 0 || logs.Len() != 0 {
		t.Fatalf("probes: %d spans, logs %q", len(rec.Ended()), logs.String())
	}
	get("/things")
	if len(rec.Ended()) != 1 || logs.Len() == 0 {
		t.Fatalf("request: %d spans, logs %q", len(rec.Ended()), logs.String())
	}
}
