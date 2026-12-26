package kafka

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/task-interleaving/internal/application/outbox"
)

func TestRelaySinkStartsOneProducerSpanPerMessage(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(tracenoop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	w := &fakeWriter{}
	err := NewRelaySinkWithWriter(w).Send(context.Background(),
		outbox.Message{Topic: "a", Headers: []outbox.Header{{Key: "traceparent", Value: "00-" + traceID + "-00f067aa0ba902b7-01"}}},
		outbox.Message{Topic: "b"})
	if err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 2 || spans[0].SpanKind() != trace.SpanKindProducer || spans[0].SpanContext().TraceID().String() != traceID {
		t.Fatalf("spans = %v, want two producer spans, the first in the stored trace", spans)
	}
	for i, m := range w.got {
		want := "00-" + spans[i].SpanContext().TraceID().String() + "-" + spans[i].SpanContext().SpanID().String() + "-01"
		if len(m.Headers) != 1 || string(m.Headers[0].Value) != want {
			t.Errorf("message %d headers = %v, want traceparent %s", i, m.Headers, want)
		}
	}
}
