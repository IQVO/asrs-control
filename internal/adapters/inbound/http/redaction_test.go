package http

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type redactDBError struct{}

func (redactDBError) Error() string    { return "duplicate key value (sku)=(secret)" }
func (redactDBError) SQLState() string { return "23505" }

// redactLogs routes the default logger to a buffer for the rest of the test.
func redactLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func redactCheck(t *testing.T, sink string, buf *bytes.Buffer) {
	t.Helper()
	if got := buf.String(); strings.Contains(got, "secret") || !strings.Contains(got, "23505") {
		t.Errorf("%s logged %q", sink, got)
	}
}

func TestPanicLogDropsDatabaseValues(t *testing.T) {
	buf := redactLogs(t)
	h := recoverPanic(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(redactDBError{}) }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	redactCheck(t, "panic recovery", buf)
}
