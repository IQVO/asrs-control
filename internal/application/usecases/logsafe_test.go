package usecases

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type dbError struct{}

func (dbError) Error() string    { return "duplicate key value (tote)=(secret)" }
func (dbError) SQLState() string { return "23505" }

func TestSanitizeErrDropsDatabaseValues(t *testing.T) {
	got := sanitizeErr(fmt.Errorf("apply motion: %w", dbError{}))
	if strings.Contains(got, "secret") || !strings.Contains(got, "23505") {
		t.Fatalf("got %q", got)
	}
	if got := sanitizeErr(errors.New("a\nb")); got != "ab" {
		t.Fatalf("got %q", got)
	}
}
