// Package errdesc describes an error for a log line or a span without quoting input data
// (docs/adr/0009-observability-standard-v2.md). Decoding, timestamp and Postgres errors quote the
// offending value, so each is replaced by its class; any other text only loses CR and LF.
package errdesc

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Describe returns the loggable text of err ("" for nil).
func Describe(err error) string {
	if err == nil {
		return ""
	}
	var (
		sqlErr    interface{ SQLState() string }
		syntaxErr *json.SyntaxError
		typeErr   *json.UnmarshalTypeError
		timeErr   *time.ParseError
	)
	switch {
	case errors.As(err, &sqlErr):
		return "database error (SQLSTATE " + sqlErr.SQLState() + ")"
	case errors.As(err, &syntaxErr):
		return "invalid JSON syntax"
	case errors.As(err, &typeErr):
		// Value is "<kind>" or "number <literal>": keep the kind only.
		kind, _, _ := strings.Cut(typeErr.Value, " ")
		return "unexpected JSON " + kind + " for field " + Line(typeErr.Field)
	case errors.As(err, &timeErr):
		return "invalid timestamp"
	}
	return Line(scrub(err.Error(), err))
}

// Line strips CR and LF from s so it cannot forge a log line.
func Line(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
}
