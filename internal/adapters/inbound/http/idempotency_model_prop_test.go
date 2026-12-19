package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	ahttp "github.com/IQVO/asrs-control/internal/adapters/inbound/http"
	"github.com/IQVO/asrs-control/internal/adapters/outbound/memory"
	"github.com/IQVO/asrs-control/internal/application/usecases"
	"github.com/IQVO/asrs-control/internal/domain/layout"
)

// imRequest is one POST a client can send.
type imRequest struct{ path, body string }

var imRequests = []imRequest{
	{"/asrs/ASRS1/storage-jobs", `{"kind":"STORE","container_id":"C0","port_id":"IN1"}`},
	{"/asrs/ASRS1/storage-jobs", `{"kind":"STORE","container_id":"C1","port_id":"IN1"}`},
	{"/asrs/ASRS1/storage-jobs", `{"kind":"STORE","container_id":"C2","port_id":"IN1","reference":"leg-1"}`},
	{"/asrs/ASRS1/storage-jobs", `{"kind":"RETRIEVE","container_id":"C0"}`},
	{"/asrs/ASRS1/storage-jobs", `{"kind":"STORE","container_id":"C3","port_id":"OUT1"}`},
	{"/asrs/ASRS1/storage-jobs", `{"kind":`},
	{"/asrs/NOPE/storage-jobs", `{"kind":"STORE","container_id":"C0","port_id":"IN1"}`},
	{"/asrs/ASRS1/storage-jobs/sj-nope/cancellation", `{}`},
	{"/asrs/ASRS1/ports/OUT1/pickups", `{"container_id":"C0"}`},
}

// imFinal is the replay class of every problem type an idempotent route answers
// (docs/idempotency-replay-classes.md): FINAL answers are stored and replayed, RETRYABLE ones release
// the key.
var imFinal = map[string]bool{
	"bad-request": true, "invalid-parameter": true, "asrs-not-found": true, "storage-job-not-found": true,
	"unknown-port": true, "wrong-port-kind": true, "position-block-not-found": true,
	"unknown-container": false, "container-busy": false, "container-already-stored": false, "storage-full": false,
	"aisle-unavailable": false, "port-unreachable": false, "port-not-presenting": false, "job-not-cancellable": false,
	"job-ended": false,
}

// imAnswer is a stored answer of the model: the request it answered and what it said.
type imAnswer struct {
	req  imRequest
	code int
	body string
}

// idemModel is the oracle of the Idempotency-Key middleware over the real router: per key, the
// answer it stores (a 2xx or a FINAL refusal), nothing for a RETRYABLE one.
type idemModel struct {
	cov    *modelCoverage
	h      http.Handler
	evs    *memory.Events
	idem   *memory.Idempotency
	down   *memory.Downlink
	stored map[string]imAnswer
}

func newIdemModel(t *rapid.T, cov *modelCoverage) *idemModel {
	l := layout.Layout{ID: "ASRS1", Aisles: 1, Levels: 1, Slots: 2, DoubleDeep: true, Cost: layout.Cost{PerLevel: 1, PerSlot: 1},
		Ports: []layout.Port{{ID: "IN1", Aisle: 1, Kind: layout.PortInput}, {ID: "OUT1", Aisle: 1, Kind: layout.PortOutput}}}
	st := memory.NewStore()
	clock := memory.NewClock(time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC))
	o := &idemModel{cov: cov, evs: memory.NewEvents(st), idem: memory.NewIdempotency(st), down: memory.NewDownlink(), stored: map[string]imAnswer{}}
	uow := memory.NewUnitOfWork(st)
	svc, err := usecases.New(usecases.Deps{Layouts: []layout.Layout{l}, UoW: uow, Maps: memory.NewStorageMaps(st),
		Jobs: memory.NewStorageJobs(st), Units: memory.NewUnits(st), Capacity: memory.NewCapacities(st), Telegrams: memory.NewTelegrams(st),
		Events: o.evs, Downlink: o.down, Clock: clock, IDs: memory.NewIDs("id-"), Velocity: usecases.VelocityPolicy{Window: time.Hour, FastRetrievals: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	idem := ahttp.NewIdempotency(o.idem, uow, clock)
	o.h = ahttp.NewRouter(&ahttp.Server{Service: svc, Idempotency: idem.Middleware}, nil)
	return o
}

func (o *idemModel) post(r imRequest, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, r.path, strings.NewReader(r.body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	o.h.ServeHTTP(rec, req)
	return rec
}

func imSlug(t *rapid.T, rec *httptest.ResponseRecorder) string {
	var p struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Code == "" {
		t.Fatalf("answer %d %q is not a problem: %v", rec.Code, rec.Body.String(), err)
	}
	return p.Code
}

// send posts one request under one key and checks the answer, the key row and the side effects.
func (o *idemModel) send(t *rapid.T) {
	key := rapid.SampledFrom([]string{"k1", "k2", "k3", "k4"}).Draw(t, "key")
	r := rapid.SampledFrom(imRequests).Draw(t, "request")
	if prev, ok := o.stored[key]; ok && rapid.IntRange(0, 2).Draw(t, "same") > 0 {
		r = prev.req // a client retry: the same request under the same key
	}
	evs, cmds := len(o.evs.All()), len(o.down.Sent("ASRS1"))
	rec := o.post(r, key)
	replayed := rec.Header().Get("Idempotency-Replayed") == "true"
	prev, ok := o.stored[key]
	switch {
	case ok && prev.req == r:
		o.replayed(t, key, prev, rec, replayed)
	case ok:
		o.reused(t, key, r, prev, rec, replayed)
	default:
		o.fresh(t, key, r, rec, replayed)
	}
	firstSuccess := rec.Code >= 200 && rec.Code < 300 && !replayed
	if !firstSuccess && (len(o.evs.All()) != evs || len(o.down.Sent("ASRS1")) != cmds) {
		t.Fatalf("%d (replayed=%v) for %s under %s published or sent something", rec.Code, replayed, r.body, key)
	}
}

// replayed: a retry of the stored request gets the stored answer again, byte for byte.
func (o *idemModel) replayed(t *rapid.T, key string, prev imAnswer, rec *httptest.ResponseRecorder, replayed bool) {
	if !replayed || rec.Code != prev.code || rec.Body.String() != prev.body {
		t.Fatalf("retry of %s under %s = %d replayed=%v %q, stored %d %q", prev.req.body, key, rec.Code, replayed, rec.Body.String(), prev.code, prev.body)
	}
	o.cov.reached("replay:" + http.StatusText(prev.code))
}

// reused: the key belongs to another request.
func (o *idemModel) reused(t *rapid.T, key string, r imRequest, prev imAnswer, rec *httptest.ResponseRecorder, replayed bool) {
	if replayed || rec.Code != http.StatusConflict || imSlug(t, rec) != "idempotency-key-reused" {
		t.Fatalf("%s under %s (stored for %s) = %d replayed=%v %q, want 409 idempotency-key-reused", r.body, key, prev.req.body, rec.Code, replayed, rec.Body.String())
	}
	o.cov.reached("keyReused")
}

func (o *idemModel) fresh(t *rapid.T, key string, r imRequest, rec *httptest.ResponseRecorder, replayed bool) {
	if replayed {
		t.Fatalf("first %s under %s was answered as a replay", r.body, key)
	}
	if rec.Code >= 200 && rec.Code < 300 {
		o.stored[key] = imAnswer{r, rec.Code, rec.Body.String()}
		o.cov.reached("fresh:2xx")
		return
	}
	slug := imSlug(t, rec)
	final, known := imFinal[slug]
	if !known {
		t.Fatalf("%s answered %d %s, a problem type the model does not know", r.body, rec.Code, slug)
	}
	if final {
		o.stored[key] = imAnswer{r, rec.Code, rec.Body.String()}
		o.cov.reached("fresh:final")
		return
	}
	o.cov.reached("fresh:retryable")
}

// check: the store holds a row for exactly the keys the model stored an answer for.
func (o *idemModel) check(t *rapid.T) {
	for _, key := range []string{"k1", "k2", "k3", "k4"} {
		_, want := o.stored[key]
		if got := o.idem.Rows(key) == 1; got != want {
			t.Fatalf("key %s has a stored answer = %v, model %v", key, got, want)
		}
	}
}

func (o *idemModel) labels() []string {
	keys := make([]string, 0, len(o.stored))
	for k := range o.stored {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return []string{"storedKeys:" + strings.Join(keys, ",")}
}

func runIdemModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		o := newIdemModel(t, cov)
		cov.repeat(t, map[string]func(*rapid.T){"send": o.send}, o.check, o.labels)
	})
}

// TestIdempotencyKeyModelProp drives the real router (memory store, real use cases) with POSTs
// under a few Idempotency-Keys and checks the middleware against its model: a retry of the stored
// request is replayed byte for byte with Idempotency-Replayed: true and publishes and sends nothing;
// another request under a stored key is 409 idempotency-key-reused; a first answer is stored when it
// is a 2xx or a FINAL refusal and released when it is RETRYABLE; no refusal publishes or sends
// anything; and the key rows are exactly the stored answers.
func TestIdempotencyKeyModelProp(t *testing.T) { runIdemModel(t, nil) }

// TestIdempotencyKeyModelPropCoverage: at rapid's default 100 checks every branch is taken.
func TestIdempotencyKeyModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runIdemModel(t, cov)
	cov.require(t, "fresh:2xx", "fresh:final", "fresh:retryable", "replay:Accepted", "replay:Bad Request", "replay:Not Found",
		"replay:Unprocessable Entity", "keyReused")
}
