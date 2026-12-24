// Package reportshttp is the read-only REST inbound adapter of the analytics
// read side (ADR 0006): GET /reports/asrs-performance and /reports/freshness over a
// report.Reader, plus /healthz and /readyz. It is served by cmd/asrs-reports,
// never by cmd/api. Every error is an RFC 9457
// problem; there is no auth (fleet decision 2026-09-11) and no write route.
package reportshttp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/IQVO/asrs-control/internal/adapters/inbound/requestlog"
	"github.com/IQVO/asrs-control/internal/analytics/report"
)

// DefaultServiceName names the server spans and the HTTP metrics when the
// composition root passes no service name.
const DefaultServiceName = "asrs-control-reports"

// readyTimeout bounds the /readyz database ping.
const readyTimeout = 2 * time.Second

// maxIDLength is the bound of an id (apis/openapi.yaml Id).
const maxIDLength = 128

// Pinger is the readiness check of the analytical database.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Server holds the reader the report handlers call.
type Server struct {
	Reader report.Reader
	// Ping checks the analytical database for /readyz; nil means always ready.
	Ping Pinger
	// Now is the clock of the default range and the freshness lag
	// (time.Now when nil).
	Now func() time.Time

	draining atomic.Bool
}

// SetNotReady flips /readyz to 503 for good: the first step of the shutdown.
func (s *Server) SetNotReady() { s.draining.Store(true) }

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// NewRouter builds the router. Middleware order is the fleet observability
// standard (RequestID, otelchi, the request-duration histogram, the request
// logger, Recoverer); telemetry.Setup must have run first, because
// otelchimetric binds the global MeterProvider at construction.
func NewRouter(s *Server, logger *slog.Logger, serviceName string) http.Handler {
	if serviceName == "" {
		serviceName = DefaultServiceName
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, notFound, "no resource matches the requested path")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, methodNotAllowed, "the reports are read-only: only GET is supported")
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, statusBody{Status: "ok"}) })
	r.Get("/readyz", s.handleReadyz)
	r.Get("/reports/asrs-performance", s.handleAsrsPerformance)
	r.Get("/reports/freshness", s.handleFreshness)
	return r
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		writeJSON(w, http.StatusServiceUnavailable, statusBody{Status: "not_ready"})
		return
	}
	if s.Ping != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := s.Ping.Ping(ctx); err != nil {
			writeProblem(w, r, dependencyUnavailable, "not ready: analytical database")
			return
		}
	}
	writeJSON(w, http.StatusOK, statusBody{Status: "ready"})
}

// parseRange reads from/to; a bad range is written as a 400 and false returned.
func (s *Server) parseRange(w http.ResponseWriter, r *http.Request) (report.Range, bool) {
	q := r.URL.Query()
	rg, err := report.ParseRange(q.Get("from"), q.Get("to"), s.now())
	if err != nil {
		writeProblem(w, r, invalidRange, err.Error())
		return report.Range{}, false
	}
	return rg, true
}

func (s *Server) handleAsrsPerformance(w http.ResponseWriter, r *http.Request) {
	rg, ok := s.parseRange(w, r)
	if !ok {
		return
	}
	asrsID, ok := parseAsrsID(w, r)
	if !ok {
		return
	}
	q := report.Query{Range: rg, AsrsID: asrsID}
	var in report.Inputs
	var err error
	if in.Throughput, err = s.Reader.Throughput(r.Context(), q); err != nil {
		writeInternal(w, r, err)
		return
	}
	if in.Failures, err = s.Reader.Failures(r.Context(), q); err != nil {
		writeInternal(w, r, err)
		return
	}
	if in.Units, err = s.Reader.UnitStates(r.Context(), q); err != nil {
		writeInternal(w, r, err)
		return
	}
	if in.Capacity, err = s.Reader.Capacity(r.Context(), q); err != nil {
		writeInternal(w, r, err)
		return
	}
	asOf, err := s.Reader.LastEventAt(r.Context())
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	now := s.now()
	writeJSON(w, http.StatusOK, asrsBody(q, report.Build(in, rg, now), report.ComputeFreshness(asOf, now)))
}

// parseAsrsID reads the optional asrs_id filter; a value longer than the id
// bound or with a control character is a 400.
func parseAsrsID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.URL.Query().Get("asrs_id")
	if len(id) > maxIDLength || strings.ContainsFunc(id, unicode.IsControl) {
		writeProblem(w, r, invalidParameter, "asrs_id must be at most 128 characters without control characters")
		return "", false
	}
	return id, true
}

func (s *Server) handleFreshness(w http.ResponseWriter, r *http.Request) {
	asOf, err := s.Reader.LastEventAt(r.Context())
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	f := report.ComputeFreshness(asOf, s.now())
	writeJSON(w, http.StatusOK, freshnessOf(f))
}

type statusBody struct {
	Status string `json:"status"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
