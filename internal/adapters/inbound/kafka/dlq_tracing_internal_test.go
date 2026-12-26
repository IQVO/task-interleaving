package kafka

import (
	"context"
	"errors"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/trace"
)

type captureDLQ struct{ got []kafkago.Message }

func (c *captureDLQ) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	c.got = append(c.got, msgs...)
	return nil
}
func (c *captureDLQ) Close() error { return nil }

// The dead letter is published under the failed consume span, which has ended
// by then, and carries the producer span's traceparent.
func TestDeadLetterPublishContinuesTheConsumeSpan(t *testing.T) {
	recorder := installTracing(t)
	in := kafkago.Message{Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(testParent)}}}
	failed := traced(func(context.Context, kafkago.Message) error { return errors.New("boom") })(context.Background(), in)

	dlq := &captureDLQ{}
	if err := publishDeadLetter(context.Background(), dlq, "t.dlq", in, failed); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 2 || spans[1].SpanKind() != trace.SpanKindProducer || spans[1].Parent().SpanID() != spans[0].SpanContext().SpanID() {
		t.Fatalf("spans = %v, want the publish span under the consume span", spans)
	}
	var parents []string
	for _, h := range dlq.got[0].Headers {
		if h.Key == "traceparent" {
			parents = append(parents, string(h.Value))
		}
	}
	want := "00-" + testTraceID + "-" + spans[1].SpanContext().SpanID().String() + "-01"
	if len(parents) != 1 || parents[0] != want {
		t.Fatalf("traceparent = %v, want %s", parents, want)
	}
	if string(in.Headers[0].Value) != testParent {
		t.Fatal("the consumed message's headers were modified")
	}
}
