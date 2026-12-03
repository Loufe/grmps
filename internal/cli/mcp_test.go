package cli

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// connectMCP runs grmps mcp on a pair of pipes against the fake, with the
// KEY=VALUE settings added to its environment, and connects a client to it;
// the server must end cleanly when the client closes.
func connectMCP(t *testing.T, settings ...string) (*grampsfake.Server, *mcp.ClientSession) {
	t.Helper()
	fake, session, _ := serveMCP(t, settings...)
	return fake, session
}

// serveMCP is connectMCP that also returns end, which closes the client,
// waits for the server to end and returns what it wrote to standard error.
func serveMCP(t *testing.T, settings ...string) (*grampsfake.Server, *mcp.ClientSession, func() string) {
	t.Helper()
	return serveMCPWithArgs(t, []string{"mcp"}, settings...)
}

func serveMCPWithArgs(t *testing.T, args []string, settings ...string) (*grampsfake.Server, *mcp.ClientSession, func() string) {
	t.Helper()
	fake, _ := recordServer(t)
	setEnv(t, "GRAMPS_URL", fake.URL)
	for _, setting := range settings {
		key, value, _ := strings.Cut(setting, "=")
		setEnv(t, key, value)
	}
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	// t.Context ends before cleanup, which must see the server end on its own.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var diagnostics bytes.Buffer
	go func() {
		err := Run(ctx, "test", args, Streams{In: serverIn, Out: serverOut, Err: &diagnostics}, environment(t))
		testcheck.Check(t).Error(serverOut.Close())
		done <- err
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	end := sync.OnceValue(func() string {
		defer cancel()
		_ = session.Close()
		if err := <-done; err != nil {
			t.Errorf("mcp ended with %v: %s", err, diagnostics.String())
		}
		return diagnostics.String()
	})
	t.Cleanup(func() { end() })
	return fake, session, end
}

// callTool returns a tool call's text and whether it is an error.
func callTool(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) (string, bool) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatal(name, err)
	}
	var text strings.Builder
	for _, content := range result.Content {
		if part, ok := content.(*mcp.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	return text.String(), result.IsError
}

func TestMCPConnectSendsOrientationAndElevenAnnotatedTools(t *testing.T) {
	t.Parallel()
	_, session := connectMCP(t)
	if session.InitializeResult().Instructions != assistantTopic {
		t.Fatal("instructions are not the assistant topic")
	}
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil || len(listed.Tools) != 11 {
		t.Fatal("tools", listed, err)
	}
	for _, tool := range listed.Tools {
		hints := tool.Annotations
		switch tool.Name {
		case "gramps_write", "gramps_reviewed_write":
			// Edits, undo and some removals need no review, so neither claims to be harmless.
			if hints.ReadOnlyHint || hints.DestructiveHint != nil {
				t.Error(tool.Name, "is not a destructive write", hints)
			}
		default:
			if !hints.ReadOnlyHint {
				t.Error(tool.Name, "is not read-only")
			}
		}
		schema := tool.InputSchema.(map[string]any)
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Error(tool.Name, "admits unknown arguments", schema)
		}
		for name, property := range schema["properties"].(map[string]any) {
			property := property.(map[string]any)
			kind, ok := property["type"].(string)
			if !ok || property["description"] == "" || kind == "array" && property["items"].(map[string]any)["type"] != "string" {
				t.Errorf("%s argument %s has an unclean schema: %v", tool.Name, name, property)
			}
		}
	}
}

func TestMCPBrowserSetupSavesNamedSession(t *testing.T) {
	t.Parallel()
	fake, session, _ := serveMCPWithArgs(t, []string{"mcp", "--browser-setup"}, "GRAMPS_ACCOUNT=codex", "GRAMPS_ACCOUNT_LOCKED=1")
	const user, password = "Test Assistant", "local-test-password"
	fake.AddUser(user, password)
	if _, failed := callTool(t, session, "gramps_read", map[string]any{"args": []string{"status"}}); !failed {
		t.Fatal("a connection should require sign-in")
	}
	link, origin := browserSetupLink(t, session)
	if repeated, _ := browserSetupLink(t, session); repeated != link {
		t.Fatal("a pending sign-in link should be reused")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	form := url.Values{"server": {fake.URL}, "username": {user}, "password": {password}}
	page := browserResponse(t, client, http.MethodGet, link, "", "")
	if page.status != http.StatusOK || !strings.Contains(page.body, `type="password"`) {
		t.Fatal("missing browser sign-in form")
	}
	for _, request := range []struct {
		link, origin string
		want         int
	}{
		{origin + "/wrong-path", origin, http.StatusNotFound},
		{strings.Replace(link, "127.0.0.1", "localhost", 1), origin, http.StatusNotFound},
		{link, "https://other.example.com", http.StatusForbidden},
	} {
		if response := browserResponse(t, client, http.MethodPost, request.link, request.origin, form.Encode()); response.status != request.want {
			t.Errorf("unexpected response status %d, want %d", response.status, request.want)
		}
	}
	form.Set("password", "incorrect-password")
	page = browserResponse(t, client, http.MethodPost, link, origin, form.Encode())
	if page.status != http.StatusBadRequest || !strings.Contains(page.body, `<p role="alert">`) || strings.Contains(page.body, "incorrect-password") {
		t.Fatal("a failed sign-in should show an error without echoing the password")
	}
	form.Set("password", password)
	page = browserResponse(t, client, http.MethodPost, link, origin, form.Encode())
	if page.status != http.StatusOK || !strings.Contains(page.body, "Connected.") || strings.Contains(page.body, password) {
		t.Fatal("browser sign-in did not complete")
	}
	if next, _ := browserSetupLink(t, session); next == link {
		t.Fatal("a completed sign-in link should not be reused")
	}
	text, failed := callTool(t, session, "gramps_read", map[string]any{"args": []string{"status"}})
	if failed || !strings.Contains(text, "Fake tree") {
		t.Fatalf("MCP could not reuse the saved session: %s", text)
	}
}

func TestMCPBrowserSetupEnablesFileAccess(t *testing.T) {
	t.Parallel()
	configDir := t.TempDir()
	args := []string{"mcp", "--browser-setup"}
	settings := []string{"GRAMPS_ACCOUNT=codex", "GRAMPS_ACCOUNT_LOCKED=1", "GRAMPS_CONFIG_DIR=" + configDir}
	fake, session, end := serveMCPWithArgs(t, args, settings...)
	const user, password = "Test Assistant", "local-test-password"
	fake.AddUser(user, password)
	file := mediaLimitFile(t)
	folder, err := filepath.EvalSymlinks(filepath.Dir(file))
	if err != nil {
		t.Fatal(err)
	}
	upload := map[string]any{"args": []string{"media", "upload", filepath.Base(file), "--title", "Synthetic scan"}}
	if text, failed := callTool(t, session, "gramps_write", upload); !failed || !strings.Contains(text, "gramps_setup") || !strings.Contains(text, "Folder for files") {
		t.Fatal("upload without a folder did not direct the user to setup", text)
	}

	link, origin := browserSetupLink(t, session)
	client := &http.Client{Timeout: 10 * time.Second}
	if page := browserResponse(t, client, http.MethodGet, link, "", ""); !strings.Contains(page.body, `name="folder"`) {
		t.Fatal("setup page has no folder setting", page.body)
	}
	form := url.Values{"server": {fake.URL}, "username": {user}, "password": {password}, "folder": {configDir}}
	if page := browserResponse(t, client, http.MethodPost, link, origin, form.Encode()); page.status != http.StatusBadRequest || !strings.Contains(page.body, "where grmps keeps its logins") {
		t.Fatal("setup accepted the login folder", page.body)
	}
	form.Set("folder", folder)
	if page := browserResponse(t, client, http.MethodPost, link, origin, form.Encode()); page.status != http.StatusOK || !strings.Contains(page.body, "Connected.") {
		t.Fatal("setup refused the files folder", page.body)
	}
	if text, failed := callTool(t, session, "gramps_write", upload); failed || !strings.Contains(text, "Synthetic scan") || len(fake.Records(resource.Media)) != 1 {
		t.Fatal("the active connection could not upload from the folder", text)
	}
	if err := os.Rename(folder, folder+"-moved"); err != nil {
		t.Fatal(err)
	}
	if text, failed := callTool(t, session, "gramps_write", upload); !failed || !strings.Contains(text, "the saved folder is unavailable") || !strings.Contains(text, "gramps_setup") {
		t.Fatal("upload did not explain why the saved folder stopped working", text)
	}
	if text, failed := callTool(t, session, "gramps_read", map[string]any{"args": []string{"status"}}); failed || !strings.Contains(text, "Fake tree") {
		t.Fatal("a missing folder stopped unrelated reads", text)
	}
	end()

	fake, session, _ = serveMCPWithArgs(t, args, settings...)
	fake.AddUser(user, password)
	link, origin = browserSetupLink(t, session)
	if page := browserResponse(t, client, http.MethodGet, link, "", ""); !strings.Contains(page.body, `name="folder" value="`+folder+`"`) {
		t.Fatal("setup did not reload the selected folder", page.body)
	}
	form.Set("server", fake.URL)
	form.Set("folder", "")
	if page := browserResponse(t, client, http.MethodPost, link, origin, form.Encode()); page.status != http.StatusOK || !strings.Contains(page.body, "Connected.") {
		t.Fatal("setup could not clear the selected folder", page.body)
	}
	if text, failed := callTool(t, session, "gramps_write", upload); !failed || !strings.Contains(text, "no folder is configured") {
		t.Fatal("clearing the folder did not disable uploads", text)
	}
}

func TestMCPBrowserSetupConfirmsPlainHTTPRemoteAddress(t *testing.T) {
	t.Parallel()
	_, session, _ := serveMCPWithArgs(t, []string{"mcp", "--browser-setup"}, "GRAMPS_ACCOUNT=codex", "GRAMPS_ACCOUNT_LOCKED=1")
	link, origin := browserSetupLink(t, session)
	client := &http.Client{Timeout: 10 * time.Second}
	// 0.0.0.0 is not loopback, so it warns, yet a sign-in there fails at
	// once without leaving this computer.
	const remote, password = "http://0.0.0.0:1", "local-test-password"
	form := url.Values{"server": {remote}, "username": {"Test Assistant"}, "password": {password}}
	page := browserResponse(t, client, http.MethodPost, link, origin, form.Encode())
	if page.status != http.StatusBadRequest || !strings.Contains(page.body, "without encryption to 0.0.0.0:1") || strings.Count(page.body, `<p role="alert">`) != 1 ||
		!strings.Contains(page.body, `value="`+remote+`"`) || strings.Contains(page.body, " checked") || strings.Contains(page.body, password) {
		t.Fatal("a plain HTTP address should warn and await confirmation before sending the password")
	}
	form.Set("insecure", remote)
	page = browserResponse(t, client, http.MethodPost, link, origin, form.Encode())
	if page.status != http.StatusBadRequest || strings.Count(page.body, `<p role="alert">`) != 2 || !strings.Contains(page.body, " checked") {
		t.Fatal("a confirmed plain HTTP address should be tried")
	}
}

// browserSetupLink asks for the browser sign-in link, which must be private
// to this computer, and returns it with its origin.
func browserSetupLink(t *testing.T, session *mcp.ClientSession) (link, origin string) {
	t.Helper()
	result, failed := callTool(t, session, "gramps_setup", nil)
	_, link, found := strings.Cut(result, "\n")
	parsed, err := url.Parse(link)
	if failed || !found || err != nil || parsed.Hostname() != "127.0.0.1" || parsed.Scheme != "http" || parsed.Path == "/" {
		t.Fatalf("setup must return a private loopback link: %s", result)
	}
	return link, "http://" + parsed.Host
}

type signInResponse struct {
	status int
	body   string
}

func browserResponse(t *testing.T, client *http.Client, method, link, origin, form string) signInResponse {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, link, strings.NewReader(form))
	if err != nil {
		t.Fatal(err)
	}
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", origin)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(response.Body.Close()) }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return signInResponse{status: response.StatusCode, body: string(body)}
}

func TestMCPHelpListsReachableCommandsWithoutGlobalFlags(t *testing.T) {
	t.Parallel()
	_, session := connectMCP(t)
	text, failed := callTool(t, session, "gramps_help", nil)
	if failed || !strings.HasPrefix(text, assistantTopic) || !strings.Contains(text, "\n  people ") || !strings.Contains(text, "grmps assistant") || strings.Contains(text, "\n  api ") || strings.Contains(text, "\n  auth ") {
		t.Fatal("help overview", failed, text)
	}
	text, failed = callTool(t, session, "gramps_help", map[string]any{"command": []string{"people", "show"}})
	if failed || !strings.Contains(text, "--sections") || strings.Contains(text, "--url") {
		t.Fatal("command help", failed, text)
	}
}

func TestMCPFolderIsTheOnlyPlaceToolsReachFiles(t *testing.T) {
	t.Parallel()
	folder, outside := scopeFolder(t)
	_, session := connectMCP(t, "GRAMPS_FOLDER="+folder)
	text, failed := callTool(t, session, "gramps_help", nil)
	if failed || !strings.Contains(text, "\n  collection ") || !strings.Contains(text, "\n  backup ") {
		t.Fatal("help with a folder lacks the file commands", text)
	}
	if text, failed = callTool(t, session, "gramps_read", map[string]any{"args": []string{"collection", "people", "family.ged"}}); failed || !strings.Contains(text, "Alex") {
		t.Fatal("read a file in the folder", failed, text)
	}
	if text, failed = callTool(t, session, "gramps_read", map[string]any{"args": []string{"collection", "people", outside}}); !failed || !strings.Contains(text, "must be inside the folder") {
		t.Fatal("read a file outside the folder", failed, text)
	}
	if text, failed = callTool(t, session, "gramps_read", map[string]any{"args": []string{"--save", "saved.json", "status"}}); !failed || !strings.Contains(text, "this run only reads") {
		t.Fatal("the read tool saved a file", failed, text)
	}
	text, failed = callTool(t, session, "gramps_write", map[string]any{"args": []string{"--save", "saved.json", "status"}})
	var receipt saveReceipt
	if failed || jsoninput.Decode([]byte(text), &receipt) != nil || receipt.Saved != filepath.Join(folder, "saved.json") {
		t.Fatal("the write tool saved no file", failed, text)
	}
}

func TestMCPWithoutAFolderHasNoFileCommands(t *testing.T) {
	t.Parallel()
	// An app may pass an unset optional setting as its placeholder.
	_, session := connectMCP(t, "GRAMPS_FOLDER=${user_config.folder}")
	text, failed := callTool(t, session, "gramps_help", nil)
	if failed || strings.Contains(text, "\n  collection ") || strings.Contains(text, "\n  backup ") || !strings.Contains(text, "\n  export ") {
		t.Fatal("help without a folder", failed, text)
	}
	if text, failed = callTool(t, session, "gramps_write", map[string]any{"args": []string{"--save", "saved.json", "status"}}); !failed || !strings.Contains(text, "no folder is configured") {
		t.Fatal("saved a file without a folder", failed, text)
	}
	if text, failed = callTool(t, session, "gramps_read", map[string]any{"args": []string{"collection", "people", "family.ged"}}); !failed || !strings.Contains(text, "no folder is configured") || !strings.Contains(text, "GRAMPS_FOLDER") {
		t.Fatal("collection did not explain the missing folder", failed, text)
	}
	if text, failed = callTool(t, session, "gramps_read", map[string]any{"args": []string{"collection", "typo"}}); !failed || !strings.Contains(text, "unknown command") || !strings.Contains(text, "typo") || strings.Contains(text, "no folder is configured") {
		t.Fatal("the missing folder masked an unknown subcommand", failed, text)
	}
	if text, failed = callTool(t, session, "gramps_help", map[string]any{"command": []string{"media", "upload"}}); !failed || !strings.Contains(text, "Folder for files") {
		t.Fatal("upload help did not direct the user to the folder setting", failed, text)
	}
}

func TestMCPRefusesAFolderThatHoldsItsLogins(t *testing.T) {
	t.Parallel()
	sessions := testEnv(t).getenv("GRAMPS_CONFIG_DIR")
	for _, folder := range []string{sessions, filepath.Dir(sessions), filepath.Join(sessions, "missing"), "relative"} {
		setEnv(t, "GRAMPS_FOLDER", folder)
		_, _, err := execute(t, "", "mcp")
		if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "GRAMPS_FOLDER") {
			t.Errorf("mcp served the folder %s: %v", folder, err)
		}
	}
}

// TestMCPToolsRunInTheirScope checks that each tool's class reaches the CLI's
// scope; the scope's own rules are tested with executeScoped.
func TestMCPToolsRunInTheirScope(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I0001","primary_name":{"first_name":"Maria"}}`)
	// Errors arrive as JSON, so quotes and line breaks in a message are escaped.
	// Only a command line of the wrong shape carries usage, not a refusal.
	for _, tc := range []struct {
		tool  string
		args  []string
		want  string
		usage bool
	}{
		{"gramps_read", []string{"notes", "create", "--text", "Synthetic note"}, "this run only reads", false},
		{"gramps_read", []string{"api", "GET", "metadata/"}, `unknown command \"api\"`, true},
		{"gramps_write", []string{"people", "delete", "I0001"}, "needs review", false},
		{"gramps_read", []string{"people", "show", "@people.txt"}, "@FILE names a local file", false},
		{"gramps_read", []string{"people", "show"}, `Usage:\n  grmps people show ID|HANDLE|@FILE...`, true},
	} {
		text, failed := callTool(t, session, tc.tool, map[string]any{"args": tc.args})
		if !failed || !strings.Contains(text, tc.want) || strings.Contains(text, "Usage:") != tc.usage {
			t.Errorf("%s %v: %v %s; want %q with usage %v", tc.tool, tc.args, failed, text, tc.want, tc.usage)
		}
	}
	if writes := mutations(fake.Requests()); len(writes) != 0 || len(fake.Records(resource.People)) != 1 {
		t.Fatal("a refused call wrote", requestCalls(writes))
	}
}

func TestMCPSearchReturnsTextView(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	var query string
	fake.Override("GET /api/search/", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		query = r.URL.RawQuery
		w.Header().Set("X-Total-Count", "1")
		testcheck.Check(t).Result(fmt.Fprint(w, `[{"handle":"p1","object_type":"person","object":{"handle":"p1","gramps_id":"I0001","profile":{"name_display":"Sample, Maria","sex":"F","birth":{"date":"1880"},"death":{}}}}]`))
	})
	text, failed := callTool(t, session, "gramps_search", map[string]any{"text": "-Sample", "types": []string{"person"}})
	if failed || !strings.Contains(text, "I0001") || !strings.Contains(text, "Sample, Maria") || strings.HasPrefix(text, "{") {
		t.Fatal("search text view", failed, text)
	}
	if !strings.Contains(query, "query=-Sample") || !strings.Contains(query, "type=person") {
		t.Fatal("search request", query)
	}
}

func TestMCPShowNamesLinkedRecordsByGrampsID(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E0007","type":"Birth","date":{"dateval":[14,3,1880,false],"text":"1880-03-14"},"citation_list":[]}`)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I0001","primary_name":{"first_name":"Maria","surname_list":[{"surname":"Sample"}]},"event_ref_list":[{"ref":"e1","role":"Primary"}],"birth_ref_index":0,"attribute_list":[{"type":"Ancestry ID","value":"100:1030:200"}]}`)
	text, failed := callTool(t, session, "gramps_show", map[string]any{"type": "people", "ids": []string{"I0001"}})
	if failed || !strings.Contains(text, "Maria") || !strings.Contains(text, "E0007") || !strings.Contains(text, "Ancestry ID") || !strings.Contains(text, "100:1030:200") || strings.Contains(text, `"handle"`) {
		t.Fatal("show text view", failed, text)
	}
}

func TestMCPShowRepositoryDetailsAreOptInForLinkedSources(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Ada"},"citation_list":["c1","c2"]}`)
	fake.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1","desc":"Register image"}`)
	fake.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","page":"Folio 42","source_handle":"s1","media_list":[{"ref":"m1"}]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c2","gramps_id":"C2","page":"Folio 43","source_handle":"s1","media_list":[{"ref":"m1"}]}`)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Parish register","reporef_list":[{"ref":"r1","call_number":"Box A12"}]}`)
	fake.SeedJSON(t, "repositories", `{"handle":"r1","gramps_id":"R1","name":"Example archive"}`)

	for _, record := range []struct{ kind, id string }{{"people", "I1"}, {"media", "O1"}} {
		text, failed := callTool(t, session, "gramps_show", map[string]any{"type": record.kind, "ids": []string{record.id}})
		if failed || !strings.Contains(text, "Folio 42") || !strings.Contains(text, "Folio 43") || !strings.Contains(text, "Parish register") {
			t.Fatal(record.kind, "default view lost its citations or source", failed, text)
		}
		if strings.Contains(text, "Repositories (") || strings.Contains(text, "Box A12") {
			t.Fatal(record.kind, "default view expanded repositories", text)
		}
	}
	for _, request := range fake.Requests() {
		if strings.HasPrefix(request.Path, "/api/repositories/") {
			t.Fatal("default view fetched repository records", request.Path)
		}
	}
	people, failed := callTool(t, session, "gramps_show", map[string]any{"type": "people", "ids": []string{"I1"}, "repositories": true})
	if failed || !strings.Contains(people, "Example archive") || !strings.Contains(people, "Box A12") {
		t.Fatal("opt-in view lost its repository details", failed, people)
	}
	source, failed := callTool(t, session, "gramps_show", map[string]any{"type": "sources", "ids": []string{"S1"}})
	if failed || !strings.Contains(source, "Example archive") || !strings.Contains(source, "Box A12") {
		t.Fatal("source view lost its repository details", failed, source)
	}
	// A show command without --evidence is not given one.
	repository, failed := callTool(t, session, "gramps_show", map[string]any{"type": "repositories", "ids": []string{"R1"}})
	if failed || !strings.Contains(repository, "Example archive") {
		t.Fatal("repository view", failed, repository)
	}
}

const mcpNameEdit = `{"primary_name":{"first_name":"Marie"}}`

func TestMCPWriteAppliesInputAndReportsOutcome(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I0001","primary_name":{"first_name":"Maria"}}`)
	text, failed := callTool(t, session, "gramps_write", map[string]any{"args": []string{"people", "edit", "I0001", "--input", "@-"}, "input": mcpNameEdit})
	if failed || !strings.Contains(text, `"outcome":"updated"`) {
		t.Fatal("write outcome", failed, text)
	}
	if name := fake.Record(resource.People, "p1").Obj("primary_name").Str("first_name"); name != "Marie" {
		t.Fatal("edit not stored", name)
	}
}

func TestMCPWriteDryRunChangesNothing(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I0001","primary_name":{"first_name":"Maria"}}`)
	text, failed := callTool(t, session, "gramps_write", map[string]any{"args": []string{"people", "edit", "I0001", "--input", "@-"}, "input": mcpNameEdit, "dry_run": true})
	if failed || !strings.Contains(text, `"dry_run":true`) || !strings.Contains(text, "Marie") {
		t.Fatal("write preview", failed, text)
	}
	// Flag-like note text is a value. The command parser decides what is a flag.
	for _, value := range []string{"--", "--dry-run=false"} {
		text, failed = callTool(t, session, "gramps_write", map[string]any{"args": []string{"notes", "create", "--text", value}, "dry_run": true})
		if failed || !strings.Contains(text, `"dry_run":true`) {
			t.Fatal("preview of flag-like note text", value, failed, text)
		}
	}
	// gramps_reviewed_write previews whenever expect is absent.
	for tool, arguments := range map[string]map[string]any{"gramps_write": {"dry_run": true}, "gramps_reviewed_write": {}} {
		arguments["args"] = []string{"notes", "create", "--text"}
		text, failed = callTool(t, session, tool, arguments)
		if !failed || !strings.Contains(text, "flag needs an argument: --text") {
			t.Fatal(tool, "trailing value flag", failed, text)
		}
		arguments["args"] = []string{"notes", "create", "--text", "Synthetic note", "--dry-run=false"}
		text, failed = callTool(t, session, tool, arguments)
		if !failed || !strings.Contains(text, "preview") {
			t.Errorf("%s let a command argument override the tool preview: %s", tool, text)
		}
	}
	if writes := mutations(fake.Requests()); len(writes) != 0 {
		t.Fatal("dry run wrote", requestCalls(writes))
	}
}

func TestMCPReviewedWritePreviewsThenAppliesWithHash(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N0001","type":"Research","text":{"string":"Synthetic note","tags":[]}}`)
	deletion := []string{"notes", "delete", "N0001"}
	help, failed := callTool(t, session, "gramps_help", map[string]any{"command": deletion[:2]})
	if failed || !strings.Contains(help, "MCP previews and approvals") || !strings.Contains(help, "gramps_help") {
		t.Errorf("write help omitted the MCP review instructions: %s", help)
	}
	readable, failed := callTool(t, session, "gramps_reviewed_write", map[string]any{
		"args": append(slices.Clone(deletion), "--format", "text"),
	})
	if failed || !strings.Contains(readable, "gramps_reviewed_write") ||
		!strings.Contains(readable, "expect field") || strings.Contains(readable, "--expect=") {
		t.Errorf("readable preview gave the wrong apply instructions: %s", readable)
	}
	text, failed := callTool(t, session, "gramps_reviewed_write", map[string]any{"args": deletion})
	var preview resource.Object
	if failed || jsoninput.Decode([]byte(text), &preview) != nil || preview.Str("review_hash") == "" {
		t.Fatal("reviewed preview", failed, text)
	}
	refusedImportTool(t, session, "gramps_reviewed_write", "the tool's expect field", "notes", "delete", "N0001", "--expect", preview.Str("review_hash"))
	text, failed = callTool(t, session, "gramps_reviewed_write", map[string]any{"args": deletion, "expect": strings.Repeat("0", 64)})
	if !failed || !strings.Contains(text, "stale_review") || len(fake.Records(resource.Notes)) != 1 {
		t.Fatal("wrong hash accepted", failed, text)
	}
	text, failed = callTool(t, session, "gramps_reviewed_write", map[string]any{"args": deletion, "expect": preview.Str("review_hash")})
	if failed || !strings.Contains(text, `"outcome":"deleted"`) || len(fake.Records(resource.Notes)) != 0 {
		t.Fatal("reviewed apply", failed, text)
	}
}

func TestMCPCutsLongOutputWithNarrowingLine(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	var lines strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&lines, "Synthetic register line %d, entry for Alex Example.\n", i)
	}
	fake.Seed(t, "notes", resource.Object{"handle": "n1", "gramps_id": "N0001", "type": "Transcript", "text": resource.Object{"string": lines.String(), "tags": []any{}}})
	text, failed := callTool(t, session, "gramps_read", map[string]any{"args": []string{"notes", "show", "N0001", "--format", "text"}})
	kept, note, found := strings.Cut(text, "[Output cut to ")
	if failed || !found || len(kept) > 50_000 || !strings.HasSuffix(kept, "\n") || !strings.Contains(note, "--jq, --keys, --limit or a page size") {
		t.Fatal("long output", failed, len(text), note)
	}
}

// TestMCPCutWriteKeepsItsReportInTheServerLog creates a note whose stored
// record is too long to return; the server log keeps the whole report, so the
// write need not be repeated to read it.
func TestMCPCutWriteKeepsItsReportInTheServerLog(t *testing.T) {
	t.Parallel()
	_, session, end := serveMCP(t)
	text := strings.Repeat("Synthetic register line for Alex Example.\n", 2000) + "Last synthetic line."
	result, failed := callTool(t, session, "gramps_write", map[string]any{"args": []string{"notes", "create", "--text", "@-", "--result", "record"}, "input": text})
	if failed || strings.Contains(result, "Last synthetic line.") || !strings.Contains(result, "the user can read the first") {
		t.Fatal("long write result", failed, result[max(len(result)-300, 0):])
	}
	if log := end(); !strings.Contains(log, `gramps_write ["--error-format=json" "--lock-timeout=10s" "--deadline=2m" "notes" "create"`) || !strings.Contains(log, "Last synthetic line.") {
		t.Fatal("cut write's report missing from the server log", len(log))
	}
}

func TestMCPImageReturnsJPEGUnderSizeLimit(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O0001","mime":"image/png","path":"scan.png","desc":"Synthetic scan"}`)
	var mu sync.Mutex
	var sizes []int
	fake.Override("GET /api/media/m1/thumbnail/{size}", func(w http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		size, err := strconv.Atoi(r.PathValue("size"))
		testcheck.Check(t).Error(err)
		mu.Lock()
		sizes = append(sizes, size)
		mu.Unlock()
		// Noise compresses badly, so the largest size exceeds the limit.
		noise := image.NewGray(image.Rect(0, 0, size, size*3/4))
		random := rand.New(rand.NewPCG(1, 2))
		for i := range noise.Pix {
			noise.Pix[i] = uint8(random.UintN(256))
		}
		w.Header().Set("Content-Type", "image/png")
		testcheck.Check(t).Error(png.Encode(w, noise))
	})
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "gramps_image", Arguments: map[string]any{"media": "O0001"}})
	if err != nil || result.IsError || len(result.Content) != 2 {
		t.Fatal("image call", result.Content[0], err)
	}
	picture, ok := result.Content[0].(*mcp.ImageContent)
	if !ok || picture.MIMEType != "image/jpeg" || len(picture.Data) > 700_000 {
		t.Fatal("not a JPEG under the limit", result.Content[0])
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(picture.Data))
	caption := result.Content[1].(*mcp.TextContent).Text
	if err != nil || config.Width != 1024 || !strings.Contains(caption, "O0001: 1024x768 pixels") || !slices.Equal(sizes, []int{1568, 1024}) {
		t.Fatal("retry at the smaller size", config, err, caption, sizes)
	}
}

func TestMCPRefusesOutputThatIsNotText(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O0001","mime":"image/png","path":"scan.png"}`)
	// Larger than a call keeps, so only its size is counted past that.
	fake.SeedFile(t, "m1", slices.Concat([]byte{0x89, 'P', 'N', 'G', 0xff, 0xfe}, make([]byte, 2<<20)))
	text, failed := callTool(t, session, "gramps_read", map[string]any{"args": []string{"media", "download", "O0001", "--output", "-"}})
	if !failed || !strings.Contains(text, "2097158 bytes that are not text; use gramps_image") {
		t.Fatal("binary output returned as text", failed, text)
	}
}

// TestMCPWriteLimitDefaultsTo25Records calls a tool whose environment sets no
// limit, as a server entry with only a server and a login does.
func TestMCPWriteLimitDefaultsTo25Records(t *testing.T) {
	t.Parallel()
	fake, session := connectMCP(t)
	fake.SeedJSON(t, "events", `{"handle":"e","gramps_id":"E1","type":"Census"}`)
	args := []string{"events", "detach", "E1"}
	for i := range 26 {
		fake.SeedJSON(t, "people", fmt.Sprintf(`{"handle":"p%d","gramps_id":"I%d","birth_ref_index":-1,"event_ref_list":[{"ref":"e","role":"Primary"}]}`, i, i))
		args = append(args, "--from", fmt.Sprintf("person:I%d", i))
	}
	text, failed := callTool(t, session, "gramps_write", map[string]any{"args": args})
	if !failed || !strings.Contains(text, "up to 26 records") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("a 26-record write passed the default limit", failed, text)
	}
}

// TestMCPStoppedCallLogsItsReport stops a write while its request is at the
// server; the result may never reach the client, so the server log keeps it.
func TestMCPStoppedCallLogsItsReport(t *testing.T) {
	t.Parallel()
	fake, session, end := serveMCP(t)
	ctx, stop := context.WithCancel(t.Context())
	var arrived sync.Once
	fake.Override("POST /api/notes/", func(_ http.ResponseWriter, r *http.Request, _ http.HandlerFunc) {
		arrived.Do(stop)
		<-r.Context().Done()
	})
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "gramps_write", Arguments: map[string]any{"args": []string{"notes", "create", "--text", "Synthetic note"}}}); err == nil {
		t.Fatal("stopped call returned a result")
	}
	if log := end(); !strings.Contains(log, `gramps_write ["--error-format=json" "--lock-timeout=10s" "--deadline=2m" "notes" "create"`) || !strings.Contains(log, `"outcome":"uncertain"`) || !strings.Contains(log, "recovery") {
		t.Fatal("stopped write's report missing from the server log", log)
	}
}

func TestMCPRefusesGlobalFlags(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	_, _, err := execute(t, "", "--account", "research", "mcp")
	if ExitCode(err) != ExitUsage || !strings.Contains(err.Error(), "mcp takes no global flags (--account)") {
		t.Fatal("global flag accepted", err)
	}
	if help, _, err := execute(t, "", "mcp", "--help"); err != nil || strings.Contains(help, "Global Flags") || strings.Contains(help, "--account") {
		t.Fatal("mcp help lists the global flags it refuses", help, err)
	}
}
