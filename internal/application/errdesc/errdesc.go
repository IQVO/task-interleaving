// Package errdesc describes an error for a log line or a span without the
// values it may quote (ADR 0016): PostgreSQL error texts repeat row and
// parameter content, which must not leave this service through telemetry.
package errdesc

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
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
	return lineBreaks.Replace(withoutValues(err))
}

// withoutValues replaces each cause that quotes a value (JSON, time and number
// parsing, a request URL's query and userinfo) and keeps the wrapping context.
func withoutValues(err error) string {
	msg := err.Error()
	replace := func(cause error, desc string) {
		msg = strings.ReplaceAll(msg, cause.Error(), desc)
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		replace(syntaxErr, "invalid JSON at offset "+strconv.FormatInt(syntaxErr.Offset, 10))
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		replace(typeErr, "JSON field "+strconv.Quote(typeErr.Field)+": cannot decode into "+typeErr.Type.String())
	}
	var timeErr *time.ParseError
	if errors.As(err, &timeErr) {
		replace(timeErr, "invalid timestamp")
	}
	var numErr *strconv.NumError
	if errors.As(err, &numErr) {
		replace(numErr, "invalid number: "+numErr.Err.Error())
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		msg = strings.ReplaceAll(msg, strconv.Quote(urlErr.URL), strconv.Quote(bareURL(urlErr.URL)))
	}
	return msg
}

// bareURL is raw without its query, fragment and userinfo.
func bareURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "redacted"
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String()
}
