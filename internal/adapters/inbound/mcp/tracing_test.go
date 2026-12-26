package mcp_test

import (
	"context"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

func TestEveryToolCallHasOneBoundedSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })
	h := newHarness(t)

	for _, name := range []string{"get_station", "client-chosen-name"} {
		_, _ = h.session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: map[string]any{"stationId": "STN-none"}})
	}

	spans := recorder.Ended()
	if len(spans) != 2 || spans[0].Name() != "mcp.tool get_station" || spans[1].Name() != "mcp.tool unknown" {
		t.Fatalf("spans = %v, want mcp.tool get_station and mcp.tool unknown", spans)
	}
	for _, s := range spans {
		if s.Status().Code != codes.Error || s.Status().Description != "tool call failed" {
			t.Errorf("%s status = %+v, want Error without client text", s.Name(), s.Status())
		}
	}
}
