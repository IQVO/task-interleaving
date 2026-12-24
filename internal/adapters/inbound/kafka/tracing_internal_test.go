package kafka

import (
	"context"
	"errors"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

const (
	testTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	testParent  = "00-" + testTraceID + "-00f067aa0ba902b7-01"
)

func installTracing(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	prevT, prevP := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(prevT); otel.SetTextMapPropagator(prevP) })
	return recorder
}

// TestTracedContinuesTheProducersTrace is ADR 0015's Kafka decision: the
// consume span is a child of the span whose traceparent the outbox stored in
// the message headers, and the handler runs with that span in its context.
func TestTracedContinuesTheProducersTrace(t *testing.T) {
	recorder := installTracing(t)
	var inHandler trace.SpanContext
	h := traced(func(ctx context.Context, _ kafkago.Message) error {
		inHandler = trace.SpanContextFromContext(ctx)
		return nil
	})
	msg := kafkago.Message{Topic: "warehouse.task-interleaving.analytics",
		Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(testParent)}}}
	if err := h(context.Background(), msg); err != nil {
		t.Fatalf("handler error: %v", err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "kafka.consume warehouse.task-interleaving.analytics" {
		t.Fatalf("spans = %v, want one kafka.consume span", spans)
	}
	if got := spans[0].SpanContext().TraceID().String(); got != testTraceID {
		t.Errorf("trace id = %s, want the producer's %s", got, testTraceID)
	}
	if got := spans[0].Parent().SpanID().String(); got != "00f067aa0ba902b7" {
		t.Errorf("parent span id = %s, want the producer's span", got)
	}
	if spans[0].SpanKind() != trace.SpanKindConsumer || inHandler.TraceID().String() != testTraceID {
		t.Errorf("kind = %v, handler trace = %s", spans[0].SpanKind(), inHandler.TraceID())
	}
}

// TestTracedWithoutHeaderStartsARootAndKeepsTheError proves a message with no
// traceparent is traced as a root and the handler's error passes through
// unchanged (tracing never alters the retry/dead-letter outcome).
func TestTracedWithoutHeaderStartsARootAndKeepsTheError(t *testing.T) {
	recorder := installTracing(t)
	boom := errors.New("transient")
	err := traced(func(context.Context, kafkago.Message) error { return boom })(context.Background(), kafkago.Message{Topic: "t"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the handler's error", err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Parent().IsValid() || spans[0].Status().Code != codes.Error {
		t.Fatalf("want one root span with Error status, got %v", spans)
	}
}
