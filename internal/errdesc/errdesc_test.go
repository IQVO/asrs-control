package errdesc_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/IQVO/asrs-control/internal/errdesc"
)

func TestDescribeNeverQuotesInput(t *testing.T) {
	var dst struct {
		N string    `json:"n"`
		T time.Time `json:"t"`
	}
	_, timeErr := time.Parse(time.RFC3339, "secret-value")
	cases := map[string]error{
		"type":   json.Unmarshal([]byte(`{"n":987654}`), &dst),
		"syntax": json.Unmarshal([]byte(`secret-value`), &dst),
		"time":   fmt.Errorf("wrapped: %w", timeErr),
		"pg":     fmt.Errorf("q: %w", &pgconn.PgError{Code: "22P02", Message: `bad input "secret-value"`}),
	}
	for name, err := range cases {
		got := errdesc.Describe(err)
		if got == "" || strings.Contains(got, "secret") || strings.Contains(got, "987654") {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := errdesc.Describe(errors.New("a\r\nb")); got != "ab" {
		t.Errorf("plain error = %q", got)
	}
	if errdesc.Describe(nil) != "" {
		t.Error("nil must describe as empty")
	}
}
