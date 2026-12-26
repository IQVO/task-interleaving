//go:build integration

package pgtrace_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/task-interleaving/internal/adapters/outbound/pgtrace"
	"github.com/claudioed/task-interleaving/internal/testing/pgtest"
)

// The database comes from pgtest, which starts it through testcontainers.
var _ = tcpostgres.Run

func TestQuerySpansCarryNoValues(t *testing.T) {
	url := pgtest.URL(t)
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(tracenoop.NewTracerProvider()) })

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgtrace.NewPool(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
	var n int
	if err := pool.QueryRow(ctx, "SELECT $1::text::int", "secret-value").Scan(&n); err == nil {
		t.Fatal("want a cast error")
	}
	parent.End()

	failed := false
	for _, s := range recorder.Ended() {
		if s.InstrumentationScope().Name != "github.com/exaring/otelpgx" {
			continue
		}
		failed = failed || s.Status().Code == codes.Error
		if dump := fmt.Sprint(s.Status(), s.Attributes(), s.Events()); strings.Contains(dump, "secret-value") {
			t.Errorf("span %q carries the value: %s", s.Name(), dump)
		}
	}
	if !failed {
		t.Fatal("no otelpgx span with Error status")
	}
}
