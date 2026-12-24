package a2a

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/IQVO/asrs-control/internal/domain/capacity"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagejob"
)

// fuzzReads is a never-failing read side: every id exists.
type fuzzReads struct{}

func (fuzzReads) Job(_ context.Context, asrsID, jobID string) (*storagejob.Job, error) {
	return storagejob.Rehydrate(storagejob.State{ID: jobID, AsrsID: asrsID, Aisle: 1, Kind: storagejob.Store, ContainerID: "C-1", PortID: "IN1",
		To: layout.Position{Aisle: 1, Level: 2, Slot: 3, Depth: 1}, Status: storagejob.Queued, AcceptedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)}), nil
}

func (fuzzReads) Capacity(_ context.Context, asrsID string) (capacity.Snapshot, error) {
	return capacity.Snapshot{AsrsID: asrsID, UnitsTotal: 1, UnitsAvailable: 1, PositionsTotal: 8, PositionsFree: 8}, nil
}

// FuzzSkillRequest: any first-part JSON (a data part or a text part) is answered, never raised: the answer is
// exactly one of a result or a 400 problem (with never-failing reads there is no 404 or 500), a result never carries a
// rack position (D11), and a skill that is not offered is "unknown-skill".
func FuzzSkillRequest(f *testing.F) {
	for _, s := range []string{
		`{"skill":"job_status","arguments":{"asrsId":"ASRS1","storageJobId":"sj-1"}}`,
		`{"skill":"asrs_capacity","arguments":{"asrsId":"ASRS1"}}`,
		`{"skill":"asrs_capacity"}`, `{"skill":"job_status","arguments":{"asrsId":" ","storageJobId":"x"}}`,
		`{"skill":"asrs_capacity","arguments":{"asrsId":" ASRS1 "}}`, `{"skill":"asrs_capacity","arguments":{"asrsId":"  "}}`,
		`{"skill":"job_status","arguments":{"asrsId":" ASRS1","storageJobId":"sj-1 "}}`, `{"skill":"nope"}`, `{"skill":"job_status","arguments":{"asrsId":"A","extra":1}}`, `{}`, ``, `{"skill":"asrs_capacity","arguments":null}`,
		`{"skill":"asrs_capacity","arguments":{"asrsId":"A"}}}`, `[`,
	} {
		f.Add([]byte(s))
	}
	deps := Deps{Reads: fuzzReads{}}
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, part := range []*a2a.Part{a2a.NewTextPart(string(raw)), dataPart(raw)} {
			if part != nil {
				checkAnswer(t, deps, raw, part)
			}
		}
	})
}

// checkAnswer sends one part through the skill dispatch and checks the answer.
func checkAnswer(t *testing.T, deps Deps, raw []byte, part *a2a.Part) {
	t.Helper()
	ec := &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, part)}
	req, p := parseSkillRequest(ec)
	if p == nil {
		var dto skillDTO
		dto, p = run(context.Background(), deps, req)
		if p == nil {
			checkResult(t, req, dto)
			return
		}
	}
	if p.Status != 400 || p.Type == "" || p.Detail == "" {
		t.Fatalf("request %q answered with problem %+v, want a 400 with a type and a detail", raw, p)
	}
	if offered := req.Skill == skillJobStatus || req.Skill == skillAsrsCapacity; req.Skill != "" && !offered && p.Type != "unknown-skill" {
		t.Fatalf("skill %q is not offered but the problem is %q", req.Skill, p.Type)
	}
}

// dataPart is a data part holding raw when raw is valid JSON, else nil.
func dataPart(raw []byte) *a2a.Part {
	if !json.Valid(raw) {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return a2a.NewDataPart(v)
}

func checkResult(t *testing.T, req skillRequest, dto skillDTO) {
	t.Helper()
	if (dto.Job == nil) == (dto.Capacity == nil) || dto.summary == "" {
		t.Fatalf("skill %q answered %+v: want exactly one of job and capacity, with a summary", req.Skill, dto)
	}
	wire, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("result does not encode: %v", err)
	}
	for _, leak := range []string{`"level"`, `"slot"`, `"depth"`, `"position"`, `"from"`, `"to"`, "A1-L2"} {
		if strings.Contains(strings.ToLower(string(wire)+dto.summary), strings.ToLower(leak)) {
			t.Fatalf("result leaks a rack position (%s): %s %s", leak, wire, dto.summary)
		}
	}
	var args jobStatusArgs
	if err := decodeStrict(req.Arguments, &args); err != nil {
		t.Fatalf("a result for arguments that do not decode: %v", err)
	}
	asrsID, jobID := strings.TrimSpace(args.AsrsID), strings.TrimSpace(args.StorageJobID)
	if asrsID == "" {
		t.Fatalf("skill %q answered a request without an AS/RS id", req.Skill)
	}
	if dto.Capacity != nil && dto.Capacity.AsrsID != asrsID {
		t.Fatalf("capacity of %q for the request %q: ids are trimmed before the lookup", dto.Capacity.AsrsID, args.AsrsID)
	}
	if dto.Job != nil && (jobID == "" || dto.Job.AsrsID != asrsID || dto.Job.StorageJobID != jobID) {
		t.Fatalf("job %+v for the request %+v: ids are required and trimmed before the lookup", dto.Job, args)
	}
}
