package kafka

import (
	"github.com/IQVO/asrs-control/internal/errdesc"
)

// Event-derived values (CloudEvent ids, types, subjects, payload fields, decode
// and use-case errors) are external input: strip CR and LF before they reach a
// log attribute so a crafted event cannot forge a log line.

// sanitizeErr describes err for a log line without quoting input data ("" for a nil error).
func sanitizeErr(err error) string { return errdesc.Describe(err) }
