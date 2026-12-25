package kafka

import (
	"context"
	"errors"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"
	"go.opentelemetry.io/otel/trace"
)

// consumerTracerName is the instrumentation scope of the consume spans.
const consumerTracerName = "github.com/claudioed/task-interleaving/internal/adapters/inbound/kafka"

// messageHandler handles one consumed message (the consume loop's handle).
type messageHandler func(ctx context.Context, msg kafkago.Message) error

// traced wraps handle so every attempt runs inside a "kafka.consume <topic>"
// span whose parent is the producer's span, read from the message's W3C
// traceparent/tracestate headers (ADR 0015; the producer side injects them
// into the outbox row, ADR 0014). With no propagator installed or no header on
// the message the span is simply a root: tracing never changes the handling
// outcome, and the error is returned untouched.
func traced(handle messageHandler) messageHandler {
	return func(ctx context.Context, msg kafkago.Message) error {
		ctx = otel.GetTextMapPropagator().Extract(ctx, headerCarrier{headers: msg.Headers})
		ctx, span := otel.Tracer(consumerTracerName).Start(ctx, "kafka.consume "+msg.Topic,
			trace.WithSpanKind(trace.SpanKindConsumer),
			trace.WithAttributes(
				attribute.String("messaging.system", "kafka"),
				semconv.MessagingDestinationName(msg.Topic),
				semconv.MessagingOperationName("process"),
			),
		)
		defer span.End()
		err := handle(ctx, msg)
		if err != nil {
			desc := sanitizeErr(err)
			span.RecordError(errors.New(desc))
			span.SetStatus(codes.Error, desc)
			return &spanError{error: err, span: span.SpanContext()}
		}
		return nil
	}
}

// spanError is a handling failure that remembers its consume span, so the
// run loop's log lines and the dead-letter publish, which happen after the span
// ended, still correlate with it.
type spanError struct {
	error
	span trace.SpanContext
}

func (e *spanError) Unwrap() error { return e.error }

// withSpanOf puts the consume span of err, when it has one, into ctx.
func withSpanOf(ctx context.Context, err error) context.Context {
	var se *spanError
	if errors.As(err, &se) && se.span.IsValid() {
		return trace.ContextWithSpanContext(ctx, se.span)
	}
	return ctx
}

// headerCarrier adapts a kafka-go header slice to propagation.TextMapCarrier
// for reading the W3C trace context on the consumer side. It is read-only:
// Set is a no-op because a consumer never re-injects.
type headerCarrier struct {
	headers []kafkago.Header
}

var _ propagation.TextMapCarrier = headerCarrier{}

func (c headerCarrier) Get(key string) string {
	for _, h := range c.headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func (c headerCarrier) Set(string, string) {}

func (c headerCarrier) Keys() []string {
	keys := make([]string, 0, len(c.headers))
	for _, h := range c.headers {
		keys = append(keys, h.Key)
	}
	return keys
}
