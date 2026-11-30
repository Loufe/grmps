package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

// confirmedArgs obtains a fresh preview for tests exercising apply behavior.
func confirmedArgs(t *testing.T, base []string, args ...string) []string {
	t.Helper()
	preview := executeImport(t, base, append(append([]string{}, args...), "--dry-run")...)
	return append(append([]string{}, args...), "--expect", preview.Str("review_hash"))
}

func executeConfirmedImport(t *testing.T, base []string, args ...string) resource.Object {
	t.Helper()
	return executeImport(t, base, confirmedArgs(t, base, args...)...)
}

func TestDestructiveApplyRequiresPreviewHash(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for _, args := range [][]string{
		{"notes", "delete", "N1"},
		{"people", "merge", "I1", "I2"},
		{"server-settings", "set", "EMAIL_HOST", "--value", "smtp.example.invalid"},
		{"anniversaries", "token", "revoke"},
		{"tree", "repair"},
		{"tree", "migrate"},
		{"researcher", "edit", "--input", `{"name":"Alex Example"}`},
		{"filters", "delete", "people", "Example"},
	} {
		_, _, err := execute(t, "", append(append([]string{}, base...), args...)...)
		if err == nil || !strings.Contains(err.Error(), "requires --expect") || len(fake.Requests()) != 0 {
			t.Fatalf("unconfirmed %v reached server: %v, requests=%v", args, err, fake.Requests())
		}
	}
}
