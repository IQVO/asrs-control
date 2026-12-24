package telegram_test

import (
	"bytes"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/IQVO/asrs-control/internal/adapters/telegram"
)

// FuzzTelegramDecode: any bytes on the PLC's up topic are decoded without panicking; a telegram that decodes has an id
// and a known type, re-encodes, and its encoding is a fixed point (Encode(Decode(Encode(x))) == Encode(x)); a refused
// one is always classified MALFORMED so the receiver can NACK it.
func FuzzTelegramDecode(f *testing.F) {
	for _, s := range []string{
		`{"telegramId":"t1","type":"JOB_DONE","timestamp":"2026-11-20T08:00:00.123Z","jobId":"sj-1"}`,
		`{"telegramId":"t2","type":"UNIT_STATE","timestamp":"2026-11-20T08:00:00Z","unitId":"A1","state":"HELD"}`,
		`{"telegramId":"t3","type":"PORT_ARRIVAL","timestamp":"2026-11-20T10:00:00+02:00","portId":"OUT1","containerId":"C1"}`,
		`{"telegramId":"t4","type":"STORE","timestamp":"2026-11-20T08:00:00Z","jobId":"j","containerId":"c","portId":"IN1","to":{"aisle":1,"level":1,"slot":1,"depth":1}}`,
		`{"telegramId":"t5","type":"ACK","timestamp":"2026-11-20T08:00:00Z","ackTelegramId":"t1","accepted":false,"reason":"X"}`,
		`{"telegramId":"","type":"NOPE","timestamp":"x"}`, `{}`, `null`, `[]`, `{"telegramId":1}`, ``, `{"telegramId":"t","type":"STATE_REQUEST","timestamp":"2026-11-20T08:00:00Z"}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		tg, err := telegram.Decode(raw)
		if err != nil {
			if !bytes.Contains([]byte(err.Error()), []byte("MALFORMED")) {
				t.Fatalf("Decode(%q) refused with %q, which is not classified MALFORMED", raw, err)
			}
			return
		}
		if tg.ID == "" || tg.Type == "" {
			t.Fatalf("Decode(%q) accepted a telegram without id or type: %+v", raw, tg)
		}
		if missing := missingRequired(tg); missing != "" {
			t.Fatalf("Decode(%q) accepted a %s telegram without %s", raw, tg.Type, missing)
		}
		first, err := telegram.Encode(tg)
		if err != nil {
			t.Fatalf("a decoded telegram does not re-encode: %v (%+v)", err, tg)
		}
		again, err := telegram.Decode(first)
		if err != nil {
			t.Fatalf("Decode(Encode(x)) failed: %v on %s", err, first)
		}
		second, err := telegram.Encode(again)
		if err != nil || !bytes.Equal(first, second) {
			t.Fatalf("encoding is not a fixed point: %s then %s (%v)", first, second, err)
		}
	})
}

func genTelegram() *rapid.Generator[telegram.Telegram] {
	pos := rapid.Custom(func(t *rapid.T) *telegram.Position {
		return &telegram.Position{Aisle: rapid.IntRange(1, 4).Draw(t, "aisle"), Level: rapid.IntRange(1, 9).Draw(t, "level"),
			Slot: rapid.IntRange(1, 9).Draw(t, "slot"), Depth: rapid.IntRange(1, 2).Draw(t, "depth")}
	})
	id := rapid.StringMatching(`[A-Za-z0-9_-]{1,12}`)
	return rapid.Custom(func(t *rapid.T) telegram.Telegram {
		ts := time.Unix(rapid.Int64Range(0, 4_000_000_000).Draw(t, "sec"), rapid.Int64Range(0, 999).Draw(t, "ms")*1_000_000).UTC()
		tg := telegram.Telegram{ID: id.Draw(t, "id"), Timestamp: ts}
		accepted := rapid.Bool().Draw(t, "accepted")
		switch rapid.IntRange(0, 9).Draw(t, "type") {
		case 0:
			tg.Type, tg.JobID, tg.ContainerID, tg.PortID, tg.To = telegram.Store, id.Draw(t, "job"), id.Draw(t, "c"), "IN1", pos.Draw(t, "to")
		case 1:
			tg.Type, tg.JobID, tg.ContainerID, tg.PortID, tg.From = telegram.Retrieve, id.Draw(t, "job"), id.Draw(t, "c"), "OUT1", pos.Draw(t, "from")
		case 2:
			tg.Type, tg.JobID, tg.ContainerID, tg.From, tg.To = telegram.Move, id.Draw(t, "job"), id.Draw(t, "c"), pos.Draw(t, "from"), pos.Draw(t, "to")
		case 3:
			tg.Type, tg.JobID = telegram.Cancel, id.Draw(t, "job")
		case 4:
			tg.Type = telegram.StateRequest
		case 5:
			tg.Type, tg.AckOf, tg.Accepted = telegram.Ack, id.Draw(t, "of"), &accepted
		case 6:
			tg.Type, tg.JobID = telegram.JobDone, id.Draw(t, "job")
		case 7:
			tg.Type, tg.JobID, tg.Reason = telegram.JobFailed, id.Draw(t, "job"), id.Draw(t, "reason")
		case 8:
			tg.Type, tg.UnitID, tg.State = telegram.UnitState, "A1", rapid.SampledFrom([]string{"IDLE", "EXECUTE", "HELD"}).Draw(t, "state")
		default:
			tg.Type, tg.PortID, tg.ContainerID = telegram.PortArrival, "OUT1", rapid.SampledFrom([]string{"", "C1"}).Draw(t, "scan")
		}
		return tg
	})
}

// TestTelegramEncodeDecodeRoundTripProp: every valid telegram of every type survives Encode -> Decode field for field,
// with the timestamp at millisecond UTC precision (the wire form of the protocol), and Encode is deterministic.
func TestTelegramEncodeDecodeRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tg := genTelegram().Draw(t, "telegram")
		b, err := telegram.Encode(tg)
		if err != nil {
			t.Fatalf("a valid %s telegram does not encode: %v", tg.Type, err)
		}
		if b2, _ := telegram.Encode(tg); !bytes.Equal(b, b2) {
			t.Fatalf("Encode is not deterministic: %s vs %s", b, b2)
		}
		got, err := telegram.Decode(b)
		if err != nil {
			t.Fatalf("Decode(%s): %v", b, err)
		}
		if !got.Timestamp.Equal(tg.Timestamp) {
			t.Fatalf("timestamp %v became %v", tg.Timestamp, got.Timestamp)
		}
		got.Timestamp, tg.Timestamp = time.Time{}, time.Time{}
		if !telegramEqual(got, tg) {
			t.Fatalf("round trip changed the telegram:\n got %+v\nwant %+v\nwire %s", got, tg, b)
		}
	})
}

func telegramEqual(a, b telegram.Telegram) bool { return reflect.DeepEqual(a, b) }

// missingRequired restates the protocol's required fields per type (docs/telegram-protocol.md) and names the first
// one a telegram lacks.
func missingRequired(tg telegram.Telegram) string {
	checks := map[telegram.Type][]struct {
		name string
		ok   bool
	}{
		telegram.Store:        {{"jobId", tg.JobID != ""}, {"containerId", tg.ContainerID != ""}, {"portId", tg.PortID != ""}, {"to", tg.To != nil}},
		telegram.Retrieve:     {{"jobId", tg.JobID != ""}, {"containerId", tg.ContainerID != ""}, {"portId", tg.PortID != ""}, {"from", tg.From != nil}},
		telegram.Move:         {{"jobId", tg.JobID != ""}, {"containerId", tg.ContainerID != ""}, {"from", tg.From != nil}, {"to", tg.To != nil}},
		telegram.Cancel:       {{"jobId", tg.JobID != ""}},
		telegram.JobDone:      {{"jobId", tg.JobID != ""}},
		telegram.JobFailed:    {{"jobId", tg.JobID != ""}, {"reason", tg.Reason != ""}},
		telegram.Ack:          {{"ackTelegramId", tg.AckOf != ""}, {"accepted", tg.Accepted != nil}},
		telegram.UnitState:    {{"unitId", tg.UnitID != ""}, {"state", tg.State != ""}},
		telegram.PortArrival:  {{"portId", tg.PortID != ""}},
		telegram.StateRequest: nil,
	}
	required, known := checks[tg.Type]
	if !known {
		return "a known type"
	}
	for _, c := range required {
		if !c.ok {
			return c.name
		}
	}
	return ""
}
