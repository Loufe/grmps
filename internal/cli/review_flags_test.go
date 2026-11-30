package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestReviewFlagsShowAndEnforceConfirmationPolicy(t *testing.T) {
	t.Parallel()
	root := New("test")
	for _, tc := range []struct {
		path, usage string
	}{
		{"people delete", "(required to write)"},
		{"researcher edit", "(required to write)"},
		{"bookmarks import", "(required to write)"},
		{"names groups set", "(optional; refuses a changed review)"},
		{"bookmarks delete", "(optional; refuses a changed review)"},
		{"maps places edit", "(optional; refuses a changed review)"},
		{"names people edit", "(optional; refuses a changed review)"},
		{"media replace", "(required with --overwrite)"},
	} {
		cmd, _, err := root.Find(strings.Fields(tc.path))
		if err != nil {
			t.Fatal(err)
		}
		if flag := cmd.Flags().Lookup("expect"); flag == nil || !strings.HasSuffix(flag.Usage, tc.usage) || cmd.Flags().Lookup("dry-run") == nil {
			t.Fatalf("%s --expect help does not state %q: %v", tc.path, tc.usage, flag)
		}
	}
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd.Flags().Lookup("expect") != nil && cmd.Flags().Lookup("dry-run") == nil && cmd.CommandPath() != "grmps tree pending release" {
			t.Errorf("%s declares --expect without --dry-run", cmd.CommandPath())
		}
		for _, child := range cmd.Commands() {
			walk(child)
		}
	}
	walk(root)

	cleanEnvironment(t)
	// Every refusal comes from write.Review, the one statement of the rule,
	// and names the flag that makes --expect required.
	const always = "apply requires --expect review_hash from --dry-run; no write sent"
	finding := "sha256:" + strings.Repeat("0", 64)
	receipt := filepath.Join(t.TempDir(), "receipt.json")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"researcher", "edit", "--input", `{"name":"Alex Example"}`}, always},
		{[]string{"audit", "repair", finding, "--subject", "event:E1", "--place", "P1", "--citation", "C1"}, always},
		{[]string{"audit", "task", finding, "--subject", "person:I1"}, always},
		{[]string{"import", "file", "missing.ged", "--extension", "ged", "--target-tree", "one", "--receipt", receipt}, always},
		{[]string{"media", "replace", "O1", "missing.jpg", "--overwrite"}, "--overwrite requires --expect review_hash from --dry-run; no write sent"},
		{[]string{"media", "replace", "O1", "missing.jpg", "--missing"}, ""},
		{[]string{"maps", "places", "edit", "P1", "--clear"}, ""},
		{[]string{"names", "groups", "set", "Sampel", "Sample"}, ""},
		{[]string{"bookmarks", "add", "people", "I1"}, ""},
	} {
		_, _, err := execute(t, "", tc.args...)
		if tc.want == "" {
			if err != nil && strings.Contains(err.Error(), "requires --expect") {
				t.Fatalf("%v: --expect is not required, got %v", tc.args, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || ExitCode(err) != ExitUsage {
			t.Fatalf("%v: want usage error %q, got %v", tc.args, tc.want, err)
		}
	}
}

func TestSecondStdinClaimIsRejectedBeforeReading(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, args := range [][]string{
		{"notes", "create", "--input", "@-", "--text", "@-"},
		{"notes", "edit", "N1", "--input", "@-", "--text", "@-"},
		{"families", "add-child", "F1", "I1", "--input", "@-", "--match", "@-"},
		{"users", "create", "alex", "--password", "@-", "--input", "@-"},
		{"people", "show", "@-", "@-"},
		{"notes", "normalize", "@-", "--decode-entities", "--retype", "@-"},
		{"import", "prepare", "bundle.json", "--mapping", "mapping.json", "--accept-omission", "@-", "--accept-change", "@-"},
		{"import", "prepare", "bundle.json", "--mapping", "mapping.json", "--accept-omission", "@-", "--accept-omission", "@-"},
	} {
		_, _, err := execute(t, "synthetic input\n", args...)
		if err == nil || ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "only one input can read standard input") {
			t.Fatalf("%v: second stdin claim was not rejected: %v", args, err)
		}
	}
}
