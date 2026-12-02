package cli

import (
	"archive/zip"
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func reportResponse(t *testing.T, fake *grampsfake.Server, pattern, body string) {
	t.Helper()
	fake.Override(pattern, func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, body))
	})
}

func TestDiscoveryReportViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const filters = `{"filters":[{"name":"Review","comment":"Open questions","function":"and","invert":false,"rules":[]}],"rules":[{"rule":"HasTag","name":"Objects with tag","labels":["Tag:"],"description":"Match tags"}]}`
	reportResponse(t, fake, "GET /api/filters/{namespace}", filters)
	reportResponse(t, fake, "GET /api/filters/{$}", `{"people":`+filters+`}`)
	reportResponse(t, fake, "GET /api/types/default/{datatype}", `["Birth","Death"]`)
	reportResponse(t, fake, "GET /api/types/custom/{datatype}", `["Residence registration"]`)
	commandText(t, base, []string{"filters", "list"}, "Namespaces (1)", "Saved filters (1)", "Open questions")
	commandText(t, base, []string{"filters", "rules", "people"}, "people", "Rules (1)", "HasTag Objects with tag Match tags", "Tag:")
	commandText(t, base, []string{"types", "list", "event_types"}, "Built-in (2)", "Birth", "Custom (1)", "Residence registration")
	commandText(t, base, []string{"schema", "people", "--path", "gender"}, "gender (integer)", "female", "male")
	commandText(t, base, []string{"query-schema", "people"}, "Columns", "given_name", "Relationships", "count(events)", "Condition scope")
}

func TestServerStatusAndCapabilityViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const metadata = `{"gramps_webapi":{"version":"3.26.1"},"gramps":{"version":"6.0.8"},"database":{"name":"Example tree"},"future":9007199254740993,"default_person":"private-default"}`
	reportResponse(t, fake, "GET /api/metadata/{$}", metadata)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.URL.Path != "/api/openapi.json" {
			next(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		testcheck.Check(t).Result(fmt.Fprint(w, `{"info":{"version":"3.26.1"},"paths":{"/api/example/":{"get":{}}},"components":{"schemas":{}}}`))
	})
	view := commandText(t, base, []string{"status"}, "Example tree", "Versions (2)", "3.26.1", "6.0.8")
	if strings.Contains(view, "private-default") {
		t.Fatalf("server status exposed the default person's handle: %s", view)
	}
	out, _, err := execute(t, "", append(slices.Clone(base), "status")...)
	if err != nil || out != metadata+"\n" {
		t.Fatalf("status changed the native JSON: %v\n%s", err, out)
	}
	out, _, err = execute(t, "", append(slices.Clone(base), "--format", "text", "--jq", ".future", "status")...)
	if err != nil || out != "9007199254740993\n" {
		t.Fatalf("status projection lost the exact value: %v\n%s", err, out)
	}
	// A separate override for metadata takes precedence over the public OpenAPI fixture.
	commandText(t, base, []string{"capabilities"}, "Tested versions", "Pinned", "Missing operations", "GET /api/example/", "Native field differences")
}

func TestSearchIndexAndJobViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	reportResponse(t, fake, "GET /api/metadata/{$}", `{"database":{"name":"Example tree"},"object_counts":{"people":9},"gramps_webapi":{"version":"3.26.1"},"search":{"sifts":{"count":8},"building":true}}`)
	reportResponse(t, fake, "POST /api/search/index/{$}", `{"task":{"id":"-index;demo"}}`)
	const catalog = `[{"task_id":"index-job","state":"PENDING","name":"index_build"}]`
	reportResponse(t, fake, "GET /api/tasks/{$}", catalog)
	const observation = `{"task_id":"index-job","state":"SUCCESS","name":"index_build","result_object":{"url":"/api/media/archive/example.zip"}}`
	reportResponse(t, fake, "GET /api/tasks/{task_id}", observation)
	reportResponse(t, fake, "GET /api/media/archive/{filename}", "synthetic artifact")
	commandText(t, base, []string{"search-index", "status", "--job", "index-job"}, "Example tree", "Indexed records", "Building:", "index-job", "SUCCESS")
	commandText(t, base, []string{"search-index", "rebuild", "--full"}, "full-text", "-index;demo", "PENDING", "grmps server-job wait -- '-index;demo'")
	commandText(t, base, []string{"search-index", "rebuild", "--wait"}, "SUCCESS", "Status verified", "Indexed records")
	commandText(t, base, []string{"server-job", "list"}, "Server jobs (1)", "index-job", "index_build")
	commandText(t, base, []string{"server-job", "wait", "index-job"}, "index-job", "SUCCESS", "/api/media/archive/example.zip")
	out, _, err := execute(t, "", append(slices.Clone(base), "server-job", "get", "index-job")...)
	if err != nil || out != observation+"\n" {
		t.Fatalf("job get changed the native JSON: %v\n%s", err, out)
	}
	out, _, err = execute(t, "", append(slices.Clone(base), "server-job", "list")...)
	if err != nil || out != catalog+"\n" {
		t.Fatalf("job list changed the native JSON: %v\n%s", err, out)
	}
	destination := filepath.Join(t.TempDir(), "archive.zip")
	commandText(t, base, []string{"server-job", "download", "index-job", "--output", destination}, "Downloaded", "Bytes", destination)
}

func TestAuthenticationReportViews(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	fake := grampsfake.New(t)
	token := setupJWT("tree-example")
	fake.AcceptTokens(token)
	reportResponse(t, fake, "GET /api/users/-/{$}", `{"name":"Example","role":4}`)
	reportResponse(t, fake, "GET /api/trees/{tree_id}", `{"id":"tree-example"}`)
	const providers = `{"enabled":true,"providers":[{"id":"demo","name":"Demo","login_url":"https://gramps.example.org/api/oidc/login/?provider=demo"}]}`
	reportResponse(t, fake, "GET /api/oidc/config/{$}", providers)
	base := []string{"--url", fake.URL, "--config", filepath.Join(t.TempDir(), "session.json")}
	args := append(slices.Clone(base), "auth", "import-token", "--token", "@-", "--kind", "jwt", "--format", "text")
	out, diagnostic, err := execute(t, token, args...)
	if err != nil || !strings.Contains(out, "Example") || !strings.Contains(out, "Verified") || strings.Contains(out+diagnostic, token) {
		t.Fatalf("import token: %v\n%s\n%s", err, diagnostic, out)
	}
	commandText(t, base, []string{"auth", "status", "--check"}, "Session", "saved session", "Server user", "owner", "tree-example")
	commandText(t, base, []string{"auth", "tree", "tree-example"}, "tree-example", "Verified")
	commandText(t, base, []string{"auth", "oidc", "providers"}, "Providers (1)", "demo Demo", "auth import-token")
	commandText(t, base, []string{"auth", "oidc", "login"}, "Browser login URL", "https://gramps.example.org/api/oidc/login/", "Complete browser login")
	out, _, err = execute(t, "", append(slices.Clone(base), "auth", "oidc", "providers")...)
	const expected = `{"cli_callback_supported":false,"cli_setup":"Native browser login returns to the web UI, which consumes the one-time code. Import a private JWT pair with auth import-token.","enabled":true,"providers":[{"id":"demo","login_url":"https://gramps.example.org/api/oidc/login/?provider=demo","name":"Demo"}]}`
	if err != nil || out != expected+"\n" {
		t.Fatalf("OIDC providers changed JSON bytes: %v\n%s", err, out)
	}

}

func TestAuditReportViews(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "events", `{"handle":"internal-event","gramps_id":"E1","type":"Birth","description":"Example ceremony","citation_list":[]}`)
	commandText(t, base, []string{"audit", "rules"}, "Audit rules", "event-uncited", "Next step")
	run := []string{"audit", "run", "--subject", "event:E1", "--rule", "event-uncited"}
	out, _, err := execute(t, "", append(slices.Clone(base), run...)...)
	var decoded resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &decoded) != nil {
		t.Fatalf("audit JSON: %v\n%s", err, out)
	}
	findings := resource.List(decoded["records"])
	if len(findings) != 1 {
		t.Fatalf("expected one audit finding: %s", out)
	}
	id := findings[0].Str("id")
	view := commandText(t, base, run, "Findings (1)", "event E1", "event-uncited "+id, "Next step")
	if strings.Contains(view, "internal-event") {
		t.Fatalf("audit view exposed a native handle: %s", view)
	}
	acceptance := filepath.Join(t.TempDir(), "accept.json")
	commandText(t, base, []string{"audit", "accept", "--subject", "event:E1", "--rule", "event-uncited", "--reason", "Checked against example register", "--file", acceptance, id},
		"Acceptance file", acceptance, "Added (1)", id)
	commandText(t, base, append(slices.Clone(run), "--accepted", acceptance, "--show-accepted"), "Show accepted findings", "Disposition", "Checked against example register")
	fake.SeedJSON(t, "notes", `{"handle":"variant-note-a","gramps_id":"N1","type":"Research Note","text":{"string":"Example entry A","tags":[]}}`)
	fake.SeedJSON(t, "notes", `{"handle":"variant-note-b","gramps_id":"N2","type":"research note","text":{"string":"Example entry B","tags":[]}}`)
	commandText(t, base, []string{"audit", "run", "--all", "--rule", "note-type-variant"}, "Spellings (2)", "Research Note", "research note", "N1", "N2")

}

func TestOfflineCollectionDocumentViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	file := rootsmagicfake.New(t)
	commandText(t, base, []string{"collection", "inspect", file}, "Source file", file, "Records by type", "person")
	view := commandText(t, base, []string{"collection", "show", file, "person:1"}, "person:1 Alice Example", `nickname "Ally"`,
		"event:7 Birth 1880 (Primary)", "event:9 Marriage about 1879 (Family)", "father: Birth", "mother: unknown relationship", "Register scan scans/page.jpg (not checked, cropped)")
	if strings.Contains(view, "RootsMagic relationship 1") || strings.Contains(view, "snapshot-uuid-1") {
		t.Fatalf("collection show exposed native fields: %s", view)
	}
	bundle := filepath.Join(t.TempDir(), "branch.json")
	commandText(t, base, []string{"collection", "extract", file, "--person", "person:1", "--output", bundle}, "Bundle", bundle, "Selected people (1)", "person:1")
	if len(fake.Requests()) != 0 {
		t.Fatalf("Offline reads contacted the server: %v", fake.Requests())
	}
}

func TestImportPreparationDocumentViews(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	bundle := collection.Bundle{
		Version: collection.BundleVersion, Origin: collection.Origin{Format: "test", SHA256: strings.Repeat("a", 64)},
		Complete: true, Selected: []string{"person:1"}, Selection: collection.Selection{People: []string{"person:1"}, MaxPeople: 10},
		Records: []collection.Record{
			{Ref: "person:1", Kind: "person", Person: &collection.Person{Gender: "unknown"}},
			{Ref: "name:1", Kind: "name", Name: &collection.Name{Given: "Alice", Surname: "Example"}},
		},
		Links: []collection.Link{{From: "person:1", To: "name:1", Kind: "name"}},
	}
	branch := filepath.Join(t.TempDir(), "branch.json")
	if err := writeNewJSON(branch, bundle); err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(t.TempDir(), "mapping.json")
	commandText(t, base, []string{"import", "match", branch, "--create-unmatched", "--output", mapping}, "Mapping decisions", "Unresolved records (0)", "create", mapping)
	commandText(t, base, []string{"import", "prepare", branch, "--mapping", mapping, "--dry-run"},
		"Dry run", "Review hash", "Record steps", "grmps import prepare", "--output=OUTPUT_FILE", "--expect=")
	plan := filepath.Join(t.TempDir(), "plan.json")
	commandText(t, base, []string{"import", "prepare", branch, "--mapping", mapping, "--output", plan},
		"Reconciliation plan "+plan, "Source format", "Baseline records", "Planned steps")

}

func TestBackupDocumentViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	tree := strings.Replace(validTreeXML, "<people/>", `<objects><object handle="private-missing" id="O2"><file src="missing.jpg"/></object></objects>`, 1)
	reportResponse(t, fake, "GET /api/exporters/{extension}/file", tree)
	reportResponse(t, fake, "POST /api/media/archive/{$}", `{"file_name":"example.zip","url":"/api/media/archive/example.zip"}`)
	var archive bytes.Buffer
	zipWriter := zip.NewWriter(&archive)
	entry, err := zipWriter.Create("example.jpg")
	testcheck.Require(t).Error(err)
	testcheck.Require(t).Result(fmt.Fprint(entry, "example"))
	testcheck.Require(t).Error(zipWriter.Close())
	reportResponse(t, fake, "GET /api/media/archive/{filename}", archive.String())
	root := t.TempDir()
	out, _, err := execute(t, "", append(slices.Clone(base), "--format", "text", "backup", filepath.Join(root, "tree"))...)
	if err == nil || !strings.Contains(out, "Media archive") || !strings.Contains(out, "missing.jpg (1 references) O2") ||
		!strings.Contains(out, "unchanged during backup") || strings.Contains(out, "private-missing") {
		t.Fatalf("partial backup lost saved paths, evidence or consistency: %v\n%s", err, out)
	}
	fake.SeedJSON(t, "media", `{"handle":"hidden-file","gramps_id":"O1","path":"example.jpg"}`)
	fake.SeedJSON(t, "media", `{"handle":"private-missing","gramps_id":"O2","path":"missing.jpg","checksum":"0"}`)
	fake.SeedFile(t, "hidden-file", []byte("example"))
	out, _, err = execute(t, "", append(slices.Clone(base), "--format", "text", "backup", "media", filepath.Join(root, "media"))...)
	if err == nil || !strings.Contains(out, "example.jpg (server checksum unavailable)") || !strings.Contains(out, "O2 missing.jpg Download returned HTTP 404") ||
		strings.Contains(out, "private-missing") || strings.Contains(out, "hidden-file") {
		t.Fatalf("partial media mirror lost its actions or leaked handles: %v\n%s", err, out)
	}
}

func TestGazetteerDocumentViews(t *testing.T) {
	t.Parallel()
	const feature = `{"id":"TEST","name":"Example Falls","concise":{"code":"TOWN"},"province":{"code":"35"},"status":{"code":"previouslyOfficial"},"latitude":45.0,"longitude":-79.0}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := feature
		if !strings.HasSuffix(r.URL.Path, "/TEST.json") {
			body = `{"items":[` + feature + `]}`
		}
		testcheck.Check(t).Result(fmt.Fprint(w, body))
	}))
	defer server.Close()
	setCGNDB(t, server.URL)
	commandText(t, nil, []string{"maps", "gazetteer", "search", "Example", "--limit", "1"}, "Candidates (1)", "Example Falls", "previously official", "45.0", "-79.0", "More candidates may exist.\nRead more with a larger --limit.\n")
	commandText(t, nil, []string{"maps", "gazetteer", "get", "TEST"}, "TEST Example Falls", "Ontario", "Latitude", "Longitude")
}
