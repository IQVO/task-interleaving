package kafka_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	kafkago "github.com/segmentio/kafka-go"

	kafkaconsumer "github.com/claudioed/task-interleaving/internal/adapters/inbound/kafka"
)

// The consumers run over the in-memory adapters (they never fail), so every outcome of a
// message is deterministic: a message that is not a CloudEvent, a type nobody handles, a
// payload that cannot be applied. The contract is that such a message is logged and skipped
// (nil), or, for a consumer that dead-letters invalid payloads, returned as the poison
// classification. Any other error would be retried as transient: forever, for a poison message.
// A panic would kill the process.

// fuzzedEventTypes are the CloudEvents types the consumers dispatch on, the four analytics types
// and one nobody handles. The fuzzer picks one by index so a mutated payload reaches every
// decode path, not just the "unknown type" early return.
var fuzzedEventTypes = []string{
	typeAvailable, typeClaimed, typeCompleted,
	typeZone, typeLocation, typeDecom, typeGeometry,
	"com.warehouse.wes.task-interleaving.stationtrip.InterleavingHintIssued",
	"com.warehouse.wes.task-interleaving.stationtrip.InterleavingHintConsumed",
	"com.warehouse.wes.task-interleaving.stationtrip.InterleavingHintExpired",
	"com.warehouse.wes.task-interleaving.policy.InterleavingPolicyDeclared",
	"com.warehouse.wes.somebody.else.Unrelated",
}

type fuzzedConsumer struct {
	name string
	// mayDeadLetter: the consumer dead-letters a payload that can never be applied, so a poison
	// error is a legitimate outcome next to nil.
	mayDeadLetter bool
	handle        func(context.Context, []byte) error
}

// fuzzWorld is a world with the layout, the site policy and an open-task pool already in place,
// so a mutated TaskCompleted / TaskClaimed reaches the hint-issuing and hint-consuming paths.
func fuzzWorld(t *testing.T) (*world, kafkaconsumer.FulfillmentUseCases, kafkaconsumer.LayoutUseCases) {
	t.Helper()
	w := newWorld()
	w.seedLayout(t)
	w.seedPolicy(t)
	lg := quietLogger()
	c := &kafkaconsumer.Consumer{Handlers: kafkaconsumer.FulfillmentHandlers(w.fulfillmentUseCases(), lg), Logger: lg}
	stockPool(t, c)
	handle(t, c, claimedMsg("e-c0", "T0", "STN-1", "2026-10-17T08:59:30Z"))
	return w, w.fulfillmentUseCases(), w.layoutUseCases()
}

func fuzzedConsumers(t *testing.T) []fuzzedConsumer {
	t.Helper()
	lg := quietLogger()
	dlq := &fakeDLQWriter{}
	var out []fuzzedConsumer
	for _, deadLetter := range []bool{false, true} {
		_, fulfillment, layout := fuzzWorld(t)
		suffix := " (skip invalid)"
		if deadLetter {
			suffix = " (dead-letter invalid)"
		}
		for name, handlers := range map[string]map[string]kafkaconsumer.HandlerFunc{
			"fulfillment": kafkaconsumer.FulfillmentHandlers(fulfillment, lg),
			"layout":      kafkaconsumer.LayoutHandlers(layout, lg),
		} {
			c := &kafkaconsumer.Consumer{Name: name, Handlers: handlers, Logger: lg}
			if deadLetter {
				c.DLQ, c.DeadLetterInvalid = dlq, true
			}
			out = append(out, fuzzedConsumer{name: name + suffix, mayDeadLetter: deadLetter, handle: c.HandleMessage})
		}
	}
	analytics := &kafkaconsumer.AnalyticsConsumer{Projection: &fakeProjection{}, DLQ: dlq, DLQTopic: "t.dlq", Logger: lg}
	return append(out, fuzzedConsumer{
		name: "analytics", handle: func(ctx context.Context, raw []byte) error {
			return analytics.HandleMessage(ctx, kafkago.Message{Value: raw})
		},
	})
}

func requireDeterministic(t *testing.T, c fuzzedConsumer, err error, what string, in []byte) {
	t.Helper()
	if err == nil || (c.mayDeadLetter && errors.Is(err, kafkaconsumer.ErrPoison)) {
		return
	}
	t.Fatalf("%s consumer returned %v for %s %q: a deterministic message must be skipped or dead-lettered, never retried", c.name, err, what, in)
}

func fuzzedEnvelope(id, typ string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/fuzz", "type": typ,
		"time": "2026-10-17T09:00:00Z", "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// FuzzConsumersHandleEventData: a well-formed CloudEvents 1.0 envelope around ANY data payload
// never panics a consumer and never makes it return a retryable error.
func FuzzConsumersHandleEventData(f *testing.F) {
	f.Add(uint8(0), "e-1", []byte(`{"task_id":"T-1","task_type":"PICK","site_id":"S1","from_location":"A","to_location":"A","required_capabilities":["PICK"],"priority_band":"P1"}`))
	f.Add(uint8(1), "e-2", []byte(`{"task_id":"T0","task_type":"PICK","station_id":"STN-1","claimed_at":"2026-10-17T08:59:30Z"}`))
	f.Add(uint8(2), "e-3", []byte(`{"task_id":"T0","station_id":"STN-1"}`))
	f.Add(uint8(3), "e-4", []byte(`{"zoneId":"z1","siteCode":"S1","zoneCode":"FWD"}`))
	f.Add(uint8(6), "e-5", []byte(`{"locationCode":"A","xM":3,"yM":0}`))
	f.Add(uint8(6), "e-6", []byte(`{"locationCode":"A","xM":1e999,"yM":0,"zM":0}`))
	f.Add(uint8(7), "e-7", []byte(`{"hint_id":"hint-1","station_id":"","site_id":"S1","expires_at":"soon"}`))
	f.Add(uint8(2), "", []byte(`null`))
	f.Add(uint8(5), "e-8", []byte(`[]`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id string, data []byte) {
		typ := fuzzedEventTypes[int(typeIdx)%len(fuzzedEventTypes)]
		raw := fuzzedEnvelope(id, typ, data)
		if raw == nil {
			t.Skip()
		}
		for _, c := range fuzzedConsumers(t) {
			requireDeterministic(t, c, c.handle(context.Background(), raw), "type "+typ+" data", data)
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes at all on the topic never panic a consumer and never
// make it return a retryable error (a non-CloudEvent is logged and skipped).
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(legacyFlat))
	f.Add(completedMsg("e1", "T0", "STN-1"))
	f.Add(geometryMsg("e2", "A", 1, 2, 3))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, c := range fuzzedConsumers(t) {
			requireDeterministic(t, c, c.handle(context.Background(), raw), "raw message", raw)
		}
	})
}
