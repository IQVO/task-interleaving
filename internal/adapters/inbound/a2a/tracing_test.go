package a2a_test

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	inbounda2a "github.com/claudioed/task-interleaving/internal/adapters/inbound/a2a"
)

// A client-chosen skill id reaches neither the span name nor its status.
func TestSkillSpanNamesAreBounded(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })
	w := newWire(t, inbounda2a.Deps{})

	w.send(t, a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(`{"skill":"client-chosen","arguments":{}}`)))
	w.send(t, a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("not json")))

	spans := recorder.Ended()
	var skills int
	for _, s := range spans {
		if s.InstrumentationScope().Name != "github.com/claudioed/task-interleaving/internal/adapters/inbound/a2a" {
			continue
		}
		skills++
		if s.Name() != "a2a.skill unknown" || s.Status().Code != codes.Error {
			t.Errorf("span %q status %+v, want a2a.skill unknown with Error", s.Name(), s.Status())
		}
	}
	if skills != 2 {
		t.Fatalf("got %d skill spans, want 2", skills)
	}
}
