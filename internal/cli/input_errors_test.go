package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalCommandErrorsPrecedeMissingSession(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	file := filepath.Join(t.TempDir(), "input.txt")
	if err := os.WriteFile(file, []byte("synthetic input"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range localCommandErrorCases(t, file) {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			_, _, err := execute(t, "", tc.args...)
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) || strings.Contains(err.Error(), "set --url") {
				t.Fatalf("local input error %q should precede session setup, got %v", tc.want, err)
			}
			var pathErr *os.PathError
			if (tc.want == "" || !errors.As(err, &pathErr)) && ExitCode(err) != ExitUsage {
				t.Fatalf("local input error exited %d, want usage: %v", ExitCode(err), err)
			}
		})
	}
}

type localCommandErrorCase struct {
	args []string
	want string
}

func localCommandErrorCases(t *testing.T, file string) []localCommandErrorCase {
	t.Helper()
	return []localCommandErrorCase{
		{[]string{"people", "edit", "I1", "--gender", "robot"}, "gender"},
		{[]string{"people", "create", "--gender", "robot"}, "gender"},
		{[]string{"sources", "create", "--set", "unsupported=value"}, "unsupported"},
		{[]string{"events", "create", "--type", "Birth", "--date", "not a date"}, "date"},
		{[]string{"events", "attach", "E1", "--to", "note:N1"}, "person"},
		{[]string{"notes", "create", "--text", "Evidence", "--to", "invalid"}, "subject"},
		{[]string{"notes", "edit", "N1", "--style", "invalid"}, "style"},
		{[]string{"media", "upload", file, "--mime", "bad mime"}, "MIME"},
		{[]string{"media", "upload", file, "--filename", "../input.txt"}, "basename"},
		{[]string{"media", "upload", file, "--to", "person:I1/citation_list"}, "must end in media_list"},
		{[]string{"media", "replace", "O1", file, "--dry-run", "--mime", "bad mime"}, "MIME"},
		{[]string{"media", "verify", "O1", filepath.Join(t.TempDir(), "absent")}, "absent"},
		{[]string{"media", "faces", "tag", "O1", "--person", "I1", "--region", "bad"}, "region"},
		{[]string{"media", "faces", "tag", "O1", "--person", "I1", "--region", "0,0,10,10", "--replace-region", "bad"}, "region"},
		{[]string{"media", "ocr", "run", "O1", "--lang", "eng", "--ocr-format", "invalid"}, "ocr-format"},
		{[]string{"maps", "places", "edit", "P1", "--latitude", "91", "--longitude", "0"}, "latitude"},
		{[]string{"tree", "verify", "--severity", "invalid"}, "severity"},
		{[]string{"tree", "restore", file, "--target-tree", "-", "--dry-run"}, "target-tree"},
		{[]string{"sync", "apply", file, "--target-tree", "tree", "--baseline", "invalid", "--dry-run"}, "transaction"},
		{[]string{"history", "object", "invalid"}, "TYPE:ID"},
		{[]string{"people", "ancestors", "I1", "--generations", "0"}, "generations"},
		{[]string{"people", "timeline", "I1", "--evidence", "invalid"}, "evidence"},
		{[]string{"places", "timeline", "P1", "--evidence", "invalid"}, "evidence"},
		{[]string{"tasks", "list", "--priority", "invalid"}, "priority"},
		{[]string{"tasks", "edit", "S1", "--subject", "invalid"}, "subject"},
		{[]string{"maps", "media", "edit", "O1", "--attribute-index", "-2", "--clear"}, "attribute index"},
		{[]string{"auth", "login", "--password", "@-"}, "--username"},
		{[]string{"tasks", "create", "Task", "--text", "Description", "--priority", "invalid"}, "priority"},
		{[]string{"names", "people", "edit", "I1", "--name", "invalid", "--group-as", "Group"}, "--name"},
		{[]string{"names", "groups", "get", "bad/name"}, "single-path-segment"},
		{[]string{"notes", "normalize", "N1"}, "decode-entities"},
		{[]string{"notes", "normalize", "N1", "--retype", "Transcript=Transcript"}, "different"},
		{[]string{"export", "options", "bad/name"}, "ID"},
		{[]string{"export", "generate", "ged", "--person-filter", "Ancestors"}, "for-person"},
		{[]string{"report", "generate", "bad/name"}, "ID"},
		{[]string{"report", "generate", "report", "--options", `{"number":2}`}, "string"},
		{[]string{"statistics", "--person-filter", "Ancestors"}, "--for-person"},
		{[]string{"people", "list", "--page", "0"}, "--page"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[]}`, "--output", "plan.json", "--max-record-changes", "-1"}, "--max-record-changes"},
		{[]string{"import", "prepare", file, "--mapping", file, "--max-image-uploads", "-1"}, "--max-image-uploads"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[]}`, "--output", "plan.json", "--max-record-changes", "0", "--max-image-uploads", "0"}, "empty"},
		{[]string{"server-job", "wait", "job", "--poll-interval", "0s"}, "poll-interval"},
		{[]string{"people", "delete", "I1", "--expect", "invalid"}, "review_hash"},
		{[]string{"tree", "create", "Example", "--quota-people", "0", "--dry-run"}, "unless a quota is nonzero"},
		{[]string{"tree", "edit", "example-tree", "--name", " Example ", "--dry-run"}, "surrounding whitespace"},
		{[]string{"server-job", "get", "bad/id"}, "job ID"},
		{[]string{"server-job", "download", "bad/id", "--output", "-"}, "job ID"},
		{[]string{"search-index", "status", "--job", "bad/id"}, "job ID"},
		{[]string{"import", "match", file, "--output", filepath.Join(t.TempDir(), "mapping.json")}, "invalid"},
		{[]string{"import", "prepare", file, "--mapping", file}, "--output"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[]}`, "--output", filepath.Join(t.TempDir(), "plan.json")}, "empty"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[{"type":"source","task":{"title":"Task","text":"Description","priority":"invalid"}}]}`, "--output", filepath.Join(t.TempDir(), "plan.json")}, "priority"},
		{[]string{"auth", "oidc", "exchange"}, "empty"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[{"type":"person","merge":{"survivor":"I1"}}]}`, "--output", "plan.json"}, "merge requires"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[{"type":"event","ref":"E1","transfer":{"from":"note:N1","to":"person:I1"}}]}`, "--output", "plan.json"}, "event subject"},
		{[]string{"reconcile", "prepare", "--input", `{"operations":[{"type":"event","ref":"E1","transfer":{"from":"person:I1","to":"person:I2","primary":"invalid"}}]}`, "--output", "plan.json"}, "--primary"},
		{[]string{"filters", "edit", "person", "Name", "--input", `{"name":"Different"}`}, "match NAME"},
		{[]string{"media", "tile", "O1", "--z", "2", "--x", "-1", "--y", "0", "--output", "tile.png"}, "nonnegative"},
		{[]string{"citations", "merge-duplicates", "--group", "C1", "--dry-run"}, "at least two"},
		{[]string{"people", "delete", "I1"}, "requires --expect"},
		{[]string{"people", "merge", "I1", "I2"}, "requires --expect"},
		{[]string{"users", "create", "alex", "--password", "@-", "--input", "@-"}, ""},
		{[]string{"users", "edit", "alex", "--input", "[]"}, ""},
		{[]string{"server-settings", "set", "SECRET_KEY", "--value", "synthetic"}, ""},
		{[]string{"events", "detach", "E1", "--from", "person:I1", "--all-roles", "--role", "Primary"}, ""},
		{[]string{"people", "clear-primary", "I1"}, ""},
		{[]string{"dna", "parse"}, ""},
		{[]string{"media", "faces", "tag", "O1", "--person", "I1", "--face", "0"}, ""},
		{[]string{"families", "add-child", "F1", "I1", "--input", "@-", "--match", "@-"}, ""},
		{[]string{"researcher", "edit"}, ""},
		{[]string{"notes", "edit", "N1", "--input", "@-", "--text", "@-"}, ""},
		{[]string{"notes", "edit", "N1"}, ""},
		{[]string{"notes", "create", "--input", "@-", "--text", "@-"}, ""},
		{[]string{"notes", "create", "--text", " "}, ""},
		{[]string{"people", "edit", "I1"}, ""},
		{[]string{"people", "edit", "I1", "--alternate-name", "Alex|Example", "--remove-alternate-name", "Alex|Example"}, ""},
		{[]string{"people", "create", "--given", "Alex", "--alternate-name", "invalid"}, ""},
		{[]string{"names", "people", "edit", "I1", "--group-as", "Example", "--clear-group"}, ""},
		{[]string{"names", "people", "edit", "I1"}, ""},
		{[]string{"report", "generate", "report", "--options", "null"}, ""},
		{[]string{"report", "generate", "report", "--option", "invalid"}, ""},
		{[]string{"maps", "media", "edit", "O1"}, ""},
		{[]string{"maps", "places", "edit", "P1", "--clear", "--latitude", "1"}, ""},
		{[]string{"maps", "places", "edit", "P1", "--clear", "--citation", "C1"}, ""},
		{[]string{"maps", "places", "edit", "P1", "--cgndb", "ABCDE", "--latitude", "1"}, ""},
		{[]string{"maps", "places", "edit", "P1", "--cgndb", "ABCDE"}, ""},
		{[]string{"maps", "places", "edit", "P1", "--latitude", "1"}, ""},
		{[]string{"people", "list", "--keys", "gramps_id", "--omit-keys", "handle"}, ""},
		{[]string{"people", "list", "--tag", " "}, ""},
		{[]string{"tasks", "edit", "S1", "--subject", "person:I1", "--clear-subjects"}, ""},
		{[]string{"anniversaries", "export", "--token", "@-"}, ""},
	}
}

func TestMissingSessionStatusAndNamedArguments(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	out, _, err := execute(t, "", "auth", "status")
	if err != nil || !strings.Contains(out, `"session":"missing"`) {
		t.Fatal("offline status did not report missing session successfully", out, err)
	}
	if _, _, err := execute(t, "", "auth", "status", "--check"); err == nil {
		t.Fatal("explicit session check succeeded without a session")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"people", "edit"}, "GRAMPS_ID|HANDLE"},
		{[]string{"media", "verify", "O1"}, "FILE"},
		{[]string{"people", "relationship", "I1"}, "SECOND"},
	} {
		if _, _, err := execute(t, "", tc.args...); err == nil || !strings.Contains(err.Error(), "missing "+tc.want+" argument") {
			t.Fatal("missing positional argument was not named", tc.args, err)
		}
	}
	if _, _, err := execute(t, "", "tasks", "create", "Task", "extra", "--text", "Description"); err == nil || strings.Contains(err.Error(), "missing") {
		t.Fatal("extra positional argument was mistaken for a missing flag value", err)
	}
	for _, input := range []string{
		`{"operations":[{"type":"person","merge":{"survivor":"I1","other":"I2"}}]}`,
		`{"operations":[{"type":"event","ref":"E1","transfer":{"from":"person:I1","to":"family:F1"}}]}`,
	} {
		if _, _, err := execute(t, "", "reconcile", "prepare", "--input", input, "--output", "plan.json"); err == nil || !strings.Contains(err.Error(), "set --url") {
			t.Fatal("valid composed operation was rejected before session setup", input, err)
		}
	}
	// Zero remains the documented unbounded default on these commands.
	if _, _, err := execute(t, "", "people", "list", "--limit", "0"); err == nil || !strings.Contains(err.Error(), "set --url") {
		t.Fatal("valid zero limit was rejected as a local input error", err)
	}
	path := filepath.Join(t.TempDir(), "missing.json")
	if _, _, err := execute(t, "", "people", "edit", "I1", "--input", "@"+path); err == nil || !strings.Contains(err.Error(), "read input from @"+path) {
		t.Fatal("raw input file error lacked command context", err)
	}
	if _, _, err := execute(t, "synthetic-token\n", "anniversaries", "export", "--token", "@-", "--output", "-"); err == nil || !strings.Contains(err.Error(), "raw calendar tokens are refused") {
		t.Fatal("raw calendar token was checked after session setup", err)
	}
	if _, _, err := execute(t, "", "schema", "unknown"); err == nil || !strings.Contains(err.Error(), "people, families") {
		t.Fatal("schema error did not name valid record types", err)
	}
	gedcom := filepath.Join(t.TempDir(), "source.ged")
	if err := os.WriteFile(gedcom, []byte("0 HEAD\n1 GEDC\n2 VERS 7.0\n0 @I1@ INDI\n1 NAME Alex /Example/\n0 TRLR\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", "collection", "show", gedcom, "I1"); err == nil || !strings.Contains(err.Error(), "use person:@I1@") {
		t.Fatal("local collection error did not suggest its typed person reference", err)
	}
}
