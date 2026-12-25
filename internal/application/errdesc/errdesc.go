// Package errdesc describes an error for a log line or a span without the
// values it may quote (ADR 0016): PostgreSQL error texts repeat row and
// parameter content, which must not leave this service through telemetry.
package errdesc

import (
	"errors"
	"strings"
)

// sqlStater is what a PostgreSQL driver error offers (pgconn.PgError), so this
// package needs no driver import.
type sqlStater interface{ SQLState() string }

var lineBreaks = strings.NewReplacer("\r", "", "\n", "")

// Describe returns a value-free text of err: the SQLSTATE of a PostgreSQL
// error, otherwise the error text without line breaks. Decode errors are made
// value-free where they are built (the consumers). "" for nil.
func Describe(err error) string {
	if err == nil {
		return ""
	}
	var pg sqlStater
	if errors.As(err, &pg) {
		return "postgres error, SQLSTATE " + lineBreaks.Replace(pg.SQLState())
	}
	return lineBreaks.Replace(err.Error())
}
