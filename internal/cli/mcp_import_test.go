package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPSelectiveRootsMagicImport(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	fake, session := connectMCP(t, "GRAMPS_FOLDER="+folder)
	fixture := rootsmagicfake.New(t, rootsmagicfake.TreeShareSupportingFixture, `
DELETE FROM ChildTable;
DELETE FROM FamilyTable;
DELETE FROM EventTable WHERE OwnerType = 1;
DELETE FROM CitationLinkTable WHERE OwnerType = 1;`)
	db, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	check := testcheck.Check(t)
	check.Error(os.WriteFile(filepath.Join(folder, "tree.rmtree"), db, 0600))
	for _, dir := range []string{"scans", "other"} {
		check.Error(os.MkdirAll(filepath.Join(folder, "originals", dir), 0700))
		check.Error(os.WriteFile(filepath.Join(folder, "originals", dir, "page.jpg"), []byte("synthetic "+dir), 0600))
	}
	saveMCPImportCapture(t, session, folder)
	importTool(t, session, "gramps_write", nil, "collection", "extract", "tree.rmtree", "--person", "person:1", "--media-root", "originals", "--output", "branch.json")
	draftMCPImportEvidence(t, session, folder)
	match := importTool(t, session, "gramps_write", nil, "import", "match", "branch.json", "--result", "record", "--output", "matches.json")
	if !strings.Contains(match, `"source":"person:1"`) || strings.Contains(match, `"source":"person:2"`) {
		t.Fatal("matching did not preserve the selection", match)
	}
	help, failed := callTool(t, session, "gramps_help", map[string]any{"command": []string{"import"}})
	if failed || !strings.Contains(help, "capture-evidence") || !strings.Contains(help, "List bundle evidence") {
		t.Fatal("MCP import help did not list evidence capture and binding", help)
	}
	choices := map[string]any{"input": `{"person:1":{"action":"create"}}`}
	prep := importTool(t, session, "gramps_write", choices, "import", "prepare", "branch.json",
		"--mapping", "matches.json", "--choices", "@-", "--evidence", "@evidence-draft.json", "--dry-run", "--format", "text")
	if !strings.Contains(prep, "Apply:") || !strings.Contains(prep, "Use gramps_write") || !strings.Contains(prep, "Supply --output") {
		t.Fatal("MCP import preparation preview omitted its next step", prep)
	}
	importTool(t, session, "gramps_write", choices, "import", "prepare", "branch.json", "--mapping", "matches.json", "--choices", "@-", "--evidence", "@evidence-draft.json", "--output", "plan.json")
	importTool(t, session, "gramps_read", nil, "reconcile", "check", "plan.json")
	refusedImportTool(t, session, "gramps_write", "needs review", "reconcile", "apply", "plan.json")
	refusedImportTool(t, session, "gramps_write", "unknown command", "import", "file", "tree.rmtree")
	preview := importTool(t, session, "gramps_reviewed_write", nil, "reconcile", "apply", "plan.json")
	var review resource.Object
	check.Error(jsoninput.Decode([]byte(preview), &review))
	if review.Str("review_hash") == "" {
		t.Fatal("the apply preview has no review hash", preview)
	}
	if len(fake.Records(resource.People)) != 0 {
		t.Fatal("the preview or refused apply changed the tree")
	}
	approval := map[string]any{"expect": review.Str("review_hash")}
	args := []string{"reconcile", "apply", "plan.json", "--batch-size", "1"}
	approval["args"] = args
	if result, failed := callTool(t, session, "gramps_reviewed_write", approval); !failed || !strings.Contains(result, "apply settings changed") {
		t.Fatal("changed settings were not refused", result)
	}
	importTool(t, session, "gramps_reviewed_write", approval, "reconcile", "apply", "plan.json")
	people := fake.Records(resource.People)
	media := fake.Records(resource.Media)
	if len(people) != 1 || people[0].Obj("primary_name").Str("first_name") != "Alice" || len(media) != 2 {
		t.Fatal("unexpected imported people or media", people, media)
	}
	if !slices.ContainsFunc(media, func(image resource.Object) bool {
		if image.Str("desc") != "Alice Example baptism" {
			return false
		}
		return slices.ContainsFunc(resource.HandleValues(image, "note_list"), func(ref string) bool {
			note := fake.Record(resource.Notes, ref)
			return note.Str("type") == "Transcript" && note.Obj("text").Str("string") == mcpCaptureTranscript
		})
	}) {
		t.Fatal("MCP import lost the captured evidence", media)
	}
	if result, failed := callTool(t, session, "gramps_reviewed_write", approval); !failed || !strings.Contains(result, "progress or apply settings changed") {
		t.Fatal("the old approval was accepted after progress changed", result)
	}
	refusedImportTool(t, session, "gramps_read", "must be inside the folder", "reconcile", "check", filepath.Join(t.TempDir(), "plan.json"))
	checkMCPImportMediaPaths(t, session, folder)
}

const mcpCaptureTranscript = "Checked against the original. Alice Example baptism, entry 2."
const mcpCapture = `{
	"image_id": "opaque-media-key",
	"locator": "Example parish, p. 42, entry 2",
	"title": "Alice Example baptism",
	"date": "1880-03-14",
	"provenance": "Example parish register photographed at the archive.",
	"original_url": "https://example.invalid/image/opaque-media-key",
	"transcript": "` + mcpCaptureTranscript + `"
}`

func saveMCPImportCapture(t *testing.T, session *mcp.ClientSession, folder string) {
	t.Helper()
	check := testcheck.Check(t)
	check.Error(os.Mkdir(filepath.Join(folder, "captures"), 0700))
	save := []string{"import", "capture-evidence", "--input", "@-", "--save", "captures/example.json"}
	refusedImportTool(t, session, "gramps_read", "this run only reads", save...)
	input := map[string]any{"input": mcpCapture}
	importTool(t, session, "gramps_write", input, save...)
	if result, failed := callTool(t, session, "gramps_write", input); !failed || !strings.Contains(result, "already exists") {
		t.Fatal("MCP replaced an existing capture", result)
	}
}

func draftMCPImportEvidence(t *testing.T, session *mcp.ClientSession, folder string) {
	t.Helper()
	result := importTool(t, session, "gramps_read", nil, "import", "evidence", "branch.json",
		"--capture-dir", "captures", "--jq", `.images[] | select(.ref == "media:40")`)
	if !strings.Contains(result, "citation:30") || strings.Contains(result, mcpCaptureTranscript) {
		t.Fatal("MCP image projection should show its citation without returning the transcript", result)
	}
	importTool(t, session, "gramps_write", nil, "import", "evidence", "branch.json",
		"--capture-dir", "captures", "--jq", ".draft", "--save", "evidence-draft.json")
	check := testcheck.Check(t)
	data, err := os.ReadFile(filepath.Join(folder, "evidence-draft.json"))
	check.Error(err)
	var draft resource.Object
	check.Error(jsoninput.Decode(data, &draft))
	if draft.Obj("media").Obj("media:40").Str("transcript") != mcpCaptureTranscript {
		t.Fatal("saved MCP evidence draft lost the reading", draft)
	}
	refusedImportTool(t, session, "gramps_read", "must be inside the folder",
		"import", "evidence", "branch.json", "--capture-dir", t.TempDir())
}

func checkMCPImportMediaPaths(t *testing.T, session *mcp.ClientSession, folder string) {
	t.Helper()
	check := testcheck.Check(t)
	ctx := t.Context()
	out := t.TempDir()
	bundle, err := collection.LoadBundle(ctx, filepath.Join(folder, "branch.json"))
	check.Error(err)
	bundle.MediaRoot = out
	check.Error(writeNewJSON(filepath.Join(folder, "outside.json"), bundle))
	refusedImportTool(t, session, "gramps_read", "bundle media root must be inside", "import", "evidence", "outside.json")
	refusedImportTool(t, session, "gramps_write", "bundle media root must be inside", "import", "prepare", "outside.json", "--mapping", "matches.json", "--dry-run")

	plan := mustImportPlan(t, filepath.Join(folder, "plan.json"))
	plan.Uploads[0].File = filepath.Join(out, "page.jpg")
	check.Error(writeNewJSON(filepath.Join(folder, "outside-plan.json"), plan))
	refusedImportTool(t, session, "gramps_read", "plan media original 1 must be inside", "reconcile", "check", "outside-plan.json")
	refusedImportTool(t, session, "gramps_reviewed_write", "plan media original 1 must be inside", "reconcile", "apply", "outside-plan.json")
}

func importTool(t *testing.T, session *mcp.ClientSession, tool string, params map[string]any, args ...string) string {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	params["args"] = args
	value, failed := callTool(t, session, tool, params)
	if failed {
		t.Fatalf("%v: %s", args, value)
	}
	return value
}

func refusedImportTool(t *testing.T, session *mcp.ClientSession, tool, reason string, args ...string) {
	t.Helper()
	value, failed := callTool(t, session, tool, map[string]any{"args": args})
	if !failed || !strings.Contains(value, reason) {
		t.Fatalf("%v was not refused for %q: %s", args, reason, value)
	}
}
