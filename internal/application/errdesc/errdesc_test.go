package errdesc_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/claudioed/task-interleaving/internal/application/errdesc"
)

func TestDescribeDropsPostgresText(t *testing.T) {
	cases := map[string]error{
		"":                               nil,
		"postgres error, SQLSTATE 22P02": fmt.Errorf("query: %w", &pgconn.PgError{Code: "22P02", Message: "quoted-value"}),
		"dial tcp: refused":              errors.New("dial tcp:\n refused"),
	}
	for want, err := range cases {
		if got := errdesc.Describe(err); got != want {
			t.Errorf("Describe(%v) = %q, want %q", err, got, want)
		}
	}
}
