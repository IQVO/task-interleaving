// Package producerspan wraps one published Kafka message in a producer span
// and writes that span's W3C context into the message headers (ADR 0016).
package producerspan

import (
	"context"
	"slices"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/task-interleaving/internal/application/errdesc"
)

const tracerName = "github.com/claudioed/task-interleaving/internal/adapters/kafka/producerspan"

// carrier reads and replaces W3C headers of one message.
type carrier struct{ msg *kafkago.Message }

var _ propagation.TextMapCarrier = carrier{}

// Get returns the first header named key, or "".
func (c carrier) Get(key string) string {
	for _, h := range c.msg.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

// Set replaces every header named key with one carrying value.
func (c carrier) Set(key, value string) {
	c.msg.Headers = slices.DeleteFunc(c.msg.Headers, func(h kafkago.Header) bool { return h.Key == key })
	c.msg.Headers = append(c.msg.Headers, kafkago.Header{Key: key, Value: []byte(value)})
}

// Keys lists the header keys present.
func (c carrier) Keys() []string {
	keys := make([]string, 0, len(c.msg.Headers))
	for _, h := range c.msg.Headers {
		keys = append(keys, h.Key)
	}
	return keys
}

// Stored returns ctx continued from the trace already stored in msg's headers
// (the outbox row's), or ctx unchanged when there is none.
func Stored(ctx context.Context, msg *kafkago.Message) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, carrier{msg})
}

// Start opens the producer span of msg under ctx, replaces the trace headers
// with the span's and returns the func that ends it with the write result. The
// caller must own msg.Headers: they are modified.
func Start(ctx context.Context, topic string, msg *kafkago.Message) func(error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "kafka.publish "+topic,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationName("publish"),
		),
	)
	otel.GetTextMapPropagator().Inject(ctx, carrier{msg})
	return func(err error) {
		if err != nil {
			span.SetStatus(codes.Error, errdesc.Describe(err))
		}
		span.End()
	}
}
