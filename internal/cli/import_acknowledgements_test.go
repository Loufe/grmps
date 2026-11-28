package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestImportChangeAcknowledgementsAcceptListsAndBoundCodes(t *testing.T) {
	t.Parallel()
	fake, base, _, prior := comparisonImport(t)
	branch, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture, "UPDATE PersonTable SET Note='Updated qualification' WHERE PersonID IN (1,2);")
	mapping := saveComparisonMatches(t, base, branch, prior)
	start := len(fake.Requests())
	preview := importReview(t, base, "import", "prepare", branch, "--mapping", mapping, "--dry-run")
	groups := resource.List(preview.Obj("review_groups")["changes"])
	if len(groups) != 1 || groups[0].Str("code") != "source_changed" || groups[0].Str("count") != "2" || len(preview.Str("review_hash")) != 64 {
		t.Fatal("unresolved source reviews lost grouped counts or hash", preview)
	}
	keys := []string{}
	for _, change := range resource.List(preview.Obj("comparison")["changes"]) {
		if change["review_required"] == true {
			keys = append(keys, change.Str("key"))
		}
	}
	list := filepath.Join(t.TempDir(), "accepted.txt")
	if err := os.WriteFile(list, []byte("# inspected additive effects\n"+strings.Join(keys, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"@" + list, "source_changed"} {
		plan := filepath.Join(t.TempDir(), "plan.json")
		args := []string{"import", "prepare", branch, "--mapping", mapping, "--accept-change", value, "--output", plan}
		if value == "source_changed" {
			unbound := importReview(t, base, append(slices.Clone(args[:len(args)-2]), "--dry-run")...)
			if unbound.Str("review_hash") != preview.Str("review_hash") {
				t.Fatal("acknowledgements changed the preview hash", unbound)
			}
			args = append(args, "--expect", preview.Str("review_hash"))
		}
		executeImport(t, base, args...)
		saved := mustImportPlan(t, plan)
		if !slices.Equal(saved.Provenance.ReviewedChanges, keys) || saved.Provenance.ReviewHash != preview.Str("review_hash") {
			t.Fatal("saved plan lost the exact reviews or bound hash", saved.Provenance)
		}
	}
	for _, values := range [][]string{{"source_changed", keys[0]}, {keys[0], "source_changed"}} {
		args := []string{"import", "prepare", branch, "--mapping", mapping, "--dry-run", "--expect", preview.Str("review_hash")}
		for _, value := range values {
			args = append(args, "--accept-change", value)
		}
		out, _, err := execute(t, "", append(base, args...)...)
		if err == nil || !strings.Contains(err.Error(), "duplicate source-change") || !strings.Contains(out, preview.Str("review_hash")) {
			t.Fatal("overlapping source approvals were accepted or lost their report", out, err)
		}
	}
	if len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("import acknowledgement preparation mutated Gramps")
	}
}

func TestImportAcknowledgementListsValidateBeforeLogin(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	for _, flags := range [][]string{
		{"--accept-omission", "@" + filepath.Join(t.TempDir(), "missing")},
		{"--accept-change", "@" + filepath.Join(t.TempDir(), "missing")},
		{"--accept-omission", "@-", "--accept-change", "@-"},
	} {
		_, _, err := execute(t, "date:event:1\n", append([]string{"import", "prepare", "bundle.json", "--mapping", "mapping.json", "--dry-run"}, flags...)...)
		if err == nil || strings.Contains(err.Error(), "URL") || strings.Contains(err.Error(), "session") {
			t.Fatal("acknowledgement input error was hidden by session setup", flags, err)
		}
	}
}
