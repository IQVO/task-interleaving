package architecture

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Observability standard v2 (ADR 0016): every binary logs through
// telemetry.WithTraceContext, and every pgxpool is opened by pgtrace (otelpgx
// spans without values or error text, plus pool stats).
var (
	jsonHandler = regexp.MustCompile(`slog\.NewJSONHandler\(`)
	wrapped     = regexp.MustCompile(`telemetry\.WithTraceContext\(slog\.NewJSONHandler\(`)
	rawPool     = regexp.MustCompile(`pgxpool\.New(WithConfig)?\(`)
)

func unwrappedLoggers(src string) int {
	return len(jsonHandler.FindAllString(src, -1)) - len(wrapped.FindAllString(src, -1))
}

func untracedPool(path, src string) bool {
	return !strings.Contains(filepath.ToSlash(path), "outbound/pgtrace/") && rawPool.MatchString(src)
}

func TestLoggersCarryTraceContextAndPoolsAreTraced(t *testing.T) {
	for _, root := range []string{"../../cmd", "../../internal/adapters"} {
		if err := filepath.WalkDir(root, checkObservability(t)); err != nil {
			t.Fatal(err)
		}
	}
}

func checkObservability(t *testing.T) fs.WalkDirFunc {
	return func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if unwrappedLoggers(string(b)) > 0 {
			t.Errorf("%s: WHAT: slog JSON handler without trace ids. WHY: log lines cannot be joined to traces. FIX: wrap it in telemetry.WithTraceContext(...)", path)
		}
		if untracedPool(path, string(b)) {
			t.Errorf("%s: WHAT: pgxpool opened directly. WHY: queries are invisible in traces. FIX: use pgtrace.NewPool", path)
		}
		return nil
	}
}

func TestObservabilityDetectorsFailOnBadFixtures(t *testing.T) {
	if unwrappedLoggers(`slog.New(slog.NewJSONHandler(os.Stdout, nil))`) == 0 {
		t.Error("an unwrapped handler passed")
	}
	if !untracedPool("x.go", `pgxpool.NewWithConfig(ctx, cfg)`) || !untracedPool("x.go", `pgxpool.New(ctx, url)`) {
		t.Error("an untraced pool passed")
	}
}
