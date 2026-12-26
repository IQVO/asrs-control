package usecases

import (
	"errors"
	"strings"
)

// Event-derived values (CloudEvent ids, types, subjects, payload fields, decode
// and use-case errors) are external input: strip CR and LF before they reach a
// log attribute so a crafted event cannot forge a log line.

// sanitizeLog strips CR and LF from s before it is logged.
func sanitizeLog(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
}

// sanitizeErr describes err for a log line: a database error keeps its SQLSTATE
// only, any other text loses its line breaks ("" for a nil error).
func sanitizeErr(err error) string {
	if err == nil {
		return ""
	}
	var db interface{ SQLState() string }
	if errors.As(err, &db) {
		return "database error (SQLSTATE " + sanitizeLog(db.SQLState()) + ")"
	}
	return sanitizeLog(err.Error())
}
