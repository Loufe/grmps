package cli

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestListAndSearchSummariesAndPageNotice(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	var keys, profile []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		keys, profile = append(keys, r.URL.Query().Get("keys")), append(profile, r.URL.Query().Get("profile"))
		w.Header().Set("X-Total-Count", "45")
		if r.URL.Query().Get("page") == "4" {
			testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
			return
		}
		person := `{"handle":"h1","gramps_id":"I1","primary_name":{"first_name":"A & B"},"profile":{"name_display":"Doe, A & B","sex":"F","birth":{"date":"1900","place_name":"Rome"},"death":{}}}`
		if r.URL.Path == "/api/search/" {
			testcheck.Check(t).Result(fmt.Fprintf(w, `[{"handle":"h1","object_type":"person","object":%s}]`, person))
			return
		}
		testcheck.Check(t).Result(fmt.Fprintf(w, `[%s]`, person))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	out, diagnostics, err := execute(t, "", append(base, "people", "list", "--page", "2", "--page-size", "20")...)
	assertPaginatedPeopleSummary(t, out, err)
	if keys[0] != "handle,gramps_id,profile" || profile[0] != "self" || diagnostics != "" {
		t.Fatalf("incorrect summary request or notice: %v %v %q", keys, profile, diagnostics)
	}
	out, _, err = execute(t, "", append(base, "people", "list", "--result", "record", "--pretty")...)
	if err != nil || !strings.Contains(out, "\n  \"records\": [") || !strings.Contains(out, "primary_name") || keys[1] != "" {
		t.Fatalf("--result record --pretty did not return indented records: %v %s", err, out)
	}
	out, _, err = execute(t, "", append(base, "people", "list", "--keys", "handle")...)
	if err != nil || !strings.Contains(out, `"handle":"h1"`) || strings.Contains(out, "primary_name") || keys[2] != "handle" {
		t.Fatalf("--keys was overridden by the summary: %v %v", err, keys)
	}
	out, diagnostics, err = execute(t, "", append(base, "people", "list", "--page", "4", "--page-size", "20")...)
	if err != nil || diagnostics != "" || !strings.Contains(out, `"records":[]`) || !strings.Contains(out, `"count":0`) || !strings.Contains(out, `"next_page":null`) {
		t.Fatalf("past-the-end output lacks completeness: %s, %q", out, diagnostics)
	}
	out, _, err = execute(t, "", append(base, "search", "Doe")...)
	if err != nil || keys[4] != "" || profile[4] != "self" || !strings.Contains(out, `"type":"person"`) || strings.Contains(out, "primary_name") {
		t.Fatalf("incorrect search summary: %v %v %s", err, keys, out)
	}
	if _, _, err := execute(t, "", append(base, "search", "Doe", "--keys", "handle")...); err == nil {
		t.Fatal("search accepted --keys, which the server rejects")
	}
	out, _, err = execute(t, "", append(base, "search", "Doe", "--page", "4")...)
	if err != nil || !strings.Contains(out, `"records":[]`) {
		t.Fatalf("empty search did not retain an array: %s, %v", out, err)
	}
}

func assertPaginatedPeopleSummary(t *testing.T, out string, err error) {
	t.Helper()
	var page output.Collection[resource.Object]
	if decodeErr := jsoninput.Decode([]byte(out), &page); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	want := []resource.Object{{"birth": "1900, Rome", "gramps_id": "I1", "handle": "h1", "name": "Doe, A & B", "sex": "F"}}
	if err != nil || !reflect.DeepEqual(page.Records, want) || page.Count != 1 || page.Total == nil || *page.Total != 45 || page.Complete || page.NextPage == nil || *page.NextPage != 3 {
		t.Fatalf("incorrect summary: %v %s", err, out)
	}
}

func TestWriteResponseSummary(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	response := `[{"_class":"Note","handle":"h1","new":null,"old":{"_class":"Note","gramps_id":"N0108","handle":"h1","text":{"string":"long text"}},"type":"delete"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, response))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	out, _, err := execute(t, "", append(base, "api", "DELETE", "notes/h1")...)
	var result resource.Object
	decodeErr := jsoninput.Decode([]byte(out), &result)
	affected := resource.List(result["affected"])
	if err != nil || decodeErr != nil || result.Str("outcome") != "deleted" || result["verified"] != false || len(affected) != 1 || affected[0].Str("handle") != "h1" || affected[0].Str("gramps_id") != "N0108" || affected[0].Str("type") != "note" {
		t.Fatalf("incorrect write summary: %v %s", err, out)
	}
	out, _, err = execute(t, "", append(base, "api", "DELETE", "notes/h1", "--result", "record")...)
	if err != nil || strings.TrimSpace(out) != response {
		t.Fatalf("--result record did not return the full change list: %v %s", err, out)
	}
}

func TestNotFoundMessages(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	_, _, err := execute(t, "", append(base, "people", "get", "I0001")...)
	var apiErr *gramps.APIError
	if err == nil || !strings.HasPrefix(err.Error(), `no person with Gramps ID or handle "I0001":`) || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("unclear lookup failure: %v", err)
	}
	_, _, err = execute(t, "", append(base, "tags", "get", "ToDo")...)
	if err == nil || !strings.HasPrefix(err.Error(), `no tag with handle "ToDo":`) || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		t.Fatalf("unclear tag lookup failure: %v", err)
	}
}

func TestLockedAccountRejectsOtherSessions(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_CONFIG_DIR", t.TempDir())
	setEnv(t, "GRAMPS_ACCOUNT", "bob")
	setEnv(t, "GRAMPS_ACCOUNT_LOCKED", "1")
	for _, args := range [][]string{{"--account", "alice"}, {"--config", filepath.Join(t.TempDir(), "x.json")}} {
		_, _, err := execute(t, "", append(args, "auth", "status")...)
		if err == nil || !strings.Contains(err.Error(), `locked to account "bob"`) || ExitCode(err) != ExitUsage {
			t.Fatalf("lock bypassed with %v: %v", args, err)
		}
	}
	out, _, err := execute(t, "", "--url", "http://example.invalid", "--account", "bob", "auth", "status")
	if err != nil || !strings.Contains(out, `"account":"bob"`) {
		t.Fatalf("locked account rejected itself: %v %s", err, out)
	}
	setEnv(t, "GRAMPS_ACCOUNT", "")
	if _, _, err := execute(t, "", "--url", "http://example.invalid", "auth", "status"); err == nil || ExitCode(err) != ExitUsage {
		t.Fatal("lock without an account was accepted")
	}
}

func TestDryRunAndRecordReplacementChecks(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		testcheck.Check(t).Result(fmt.Fprint(w, `{}`))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	out, _, err := execute(t, "", append(base, "api", "delete", "people/h1", "-q", "a=b", "--dry-run")...)
	var preview map[string]any
	if err != nil || json.Unmarshal([]byte(out), &preview) != nil || preview["method"] != "DELETE" || preview["url"] != srv.URL+"/api/people/h1?a=b" || preview["body"] != nil {
		t.Fatalf("incorrect preview: %v %s", err, out)
	}
	out, _, err = execute(t, "", append(base, "api", "PUT", "people/h1", "--data", `{"handle":"h1","x":1}`, "--dry-run")...)
	if err != nil || !strings.Contains(out, `"body":{"handle":"h1","x":1}`) || !strings.Contains(out, `"validation":"request_only"`) {
		t.Fatalf("preview lost the body: %v %s", err, out)
	}
	for _, body := range []string{`{"gramps_id":"I1"}`, `{"handle":"h2"}`, `[]`, `null`, `{"handle":1}`} {
		if _, _, err := execute(t, "", append(base, "api", "PUT", "/api/people/h1", "--data", body)...); err == nil {
			t.Fatalf("accepted record replacement %s", body)
		}
	}
	if _, _, err := execute(t, "", append(base, "api", "PUT", "/api/people/h1")...); err == nil {
		t.Fatal("accepted a record replacement without a body")
	}
	if _, _, err := execute(t, "", append(base, "api", "PUT", "metadata/researcher/", "--data", `{"name":"x"}`)...); err != nil || requests != 1 {
		t.Fatalf("non-record PUT was blocked or previews sent requests: %v requests=%d", err, requests)
	}
}

func TestJobWaitAndBackup(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	f, _ := zw.Create("photo.jpg")
	testcheck.Require(t).Result(f.Write([]byte("jpeg")))
	testcheck.Require(t).Error(zw.Close())
	treeExport := compressedTree(t, strings.Replace(validTreeXML, "<people/>", `<objects><object handle="m1" id="O1"><file src="photo.jpg"/></object><object handle="m2" id="O2"><file src="photo.jpg"/></object><object handle="m3" id="O3"><file src="photo.jpg"/></object></objects>`, 1))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/exporters/gramps/file":
			testcheck.Check(t).Result(w.Write(treeExport))
		case "POST /api/media/archive/":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"t1"}}`))
		case "GET /api/tasks/t1":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"t1","state":"SUCCESS","result_object":{"file_name":"a.zip","url":"/api/media/archive/a.zip"}}`))
		case "GET /api/tasks/bad":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":"bad","state":"FAILURE","info":"disk full"}`))
		case "GET /api/tasks/missing":
			testcheck.Check(t).Result(fmt.Fprint(w, `{"task_id":null,"state":"PENDING"}`))
		case "GET /api/media/archive/a.zip":
			testcheck.Check(t).Result(w.Write(archive.Bytes()))
		case "GET /api/transactions/history/":
			testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json")}
	if _, _, err := execute(t, "", append(base, "server-job", "wait", "bad")...); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("failed job not reported: %v", err)
	}
	if _, _, err := execute(t, "", append(base, "server-job", "get", "missing")...); err == nil || !strings.Contains(err.Error(), "no background job") {
		t.Fatalf("unknown job not reported: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "backups")
	out, diagnostics, err := execute(t, "", append(base, "backup", dir)...)
	var result map[string]any
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result["media_files"] != 1.0 || result["media_records"] != 3.0 {
		t.Fatalf("incorrect backup: %v %s", err, out)
	}
	audit := result["media_audit"].(map[string]any)
	if result["complete"] != true || audit["unique_paths"] != 1.0 || audit["shared_references"] != 2.0 || strings.Contains(diagnostics, "warning") {
		t.Fatalf("shared originals reported missing: %s %q", out, diagnostics)
	}
	tree, _ := os.ReadFile(result["tree"].(string))
	media, _ := os.ReadFile(result["media"].(string))
	if !bytes.Equal(tree, treeExport) || !bytes.Equal(media, archive.Bytes()) {
		t.Fatal("backup files differ from the server's responses")
	}
}

func TestAuthStatusCheckShowsRole(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"bob","role":4}`))
	}))
	defer srv.Close()
	out, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "auth", "status", "--check")
	if err != nil || !strings.Contains(out, `"role":"owner"`) || !strings.Contains(out, `"server_user":"bob"`) {
		t.Fatalf("incorrect checked status: %v %s", err, out)
	}
}

func TestBinaryUploadAndDownload(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	payload := []byte{0xff, 0xd8, 0, '\n', 0xfe, 0xff, 0xd9}
	dir := t.TempDir()
	upload, download := filepath.Join(dir, "scan.jpg"), filepath.Join(dir, "copy.jpg")
	if err := os.WriteFile(upload, payload, 0600); err != nil {
		t.Fatal(err)
	}
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		if r.Method == "POST" {
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(body, payload) || r.Header.Get("Content-Type") != "image/jpeg" || r.Header.Get("Authorization") != "Bearer token" {
				t.Errorf("upload bytes or headers changed: %v %v", body, r.Header)
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"m1"}`))
			return
		}
		testcheck.Check(t).Result(w.Write(payload))
	}))
	defer srv.Close()
	base := []string{"--url", srv.URL, "--config", filepath.Join(dir, "absent.json")}
	args := append(append([]string{}, base...), "api", "POST", "media/", "--file", upload, "--content-type", "image/jpeg")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil || requests != 0 || !strings.Contains(out, `"bytes":7`) || strings.Contains(out, `"body"`) {
		t.Fatalf("binary preview sent a request or emitted bytes: %v %s", err, out)
	}
	if _, _, err := execute(t, "", args...); err != nil {
		t.Fatal(err)
	}
	get := append(append([]string{}, base...), "api", "GET", "media/m1/file", "--output", download)
	if _, _, err := execute(t, "", get...); err != nil {
		t.Fatal(err)
	}
	copy, _ := os.ReadFile(download)
	if !bytes.Equal(copy, payload) {
		t.Fatal("download changed the response bytes")
	}
	if _, _, err := execute(t, "", get...); err == nil || requests != 2 {
		t.Fatalf("overwrite was not refused before a request: %v %d", err, requests)
	}
	for _, flags := range [][]string{{"--data", "{}", "--file", upload}, {"--content-type", "image/jpeg"}, {"--file", upload, "--content-type", "bad\r\nheader"}} {
		if _, _, err := execute(t, "", append(append(append([]string{}, base...), "api", "POST", "media/"), flags...)...); err == nil {
			t.Fatalf("accepted invalid flags %v", flags)
		}
	}
	if _, _, err := execute(t, "", append(base, "api", "GET", "media/", "--file", upload)...); err == nil || requests != 2 {
		t.Fatalf("GET body or invalid flags reached the server: %v %d", err, requests)
	}
}

func TestFailedBinaryDownloadRemovesOutput(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveServerVersion(t, w, r) {
			return
		}
		requests++
		w.WriteHeader(500)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "copy.jpg")
	_, _, err := execute(t, "", "--url", srv.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "api", "GET", "media/m1/file", "--no-auth", "--output", path)
	if err == nil || requests != 1 {
		t.Fatalf("failed download was retried or succeeded: %v %d", err, requests)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("failed download left an output file")
	}
}

func TestGetWithBodyFailsBeforeReadingInput(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "token")
	stdin := &countingReader{}
	root := New("test")
	root.SetIn(stdin)
	root.SetOut(io.Discard)
	root.SetArgs([]string{"--url", "http://127.0.0.1:1", "api", "GET", "people/", "--data", "@-"})
	if err := root.Execute(); err == nil || stdin.reads > 0 {
		t.Fatalf("err=%v reads=%d", err, stdin.reads)
	}
}

type countingReader struct{ reads int }

func (r *countingReader) Read([]byte) (int, error) { r.reads++; return 0, io.EOF }

// TestKeysAreFieldsTheReadReturns refuses, before any request, a --keys field
// the read cannot return: an unknown one, _class and a section whose parameter
// is unset. show takes no --keys.
func TestKeysAreFieldsTheReadReturns(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1"}`)
	for _, test := range []struct{ args, want string }{
		{"get I1 --keys handle,primary_nam.first_name", `--keys field "primary_nam" is not a person field; valid fields: `},
		{"list --keys _class", `--keys field "_class" is not a person field`},
		{"get I1 I1 --keys handle,backlinks", `--keys field "backlinks" comes back only when the read sets backlinks`},
		{"list --keys soundex", `--keys field "soundex" comes back only when the read sets soundex`},
		{"show I1 --keys handle", "unknown flag: --keys"},
	} {
		_, _, err := execute(t, "", append(append(slices.Clone(base), "people"), strings.Fields(test.args)...)...)
		if ExitCode(err) != ExitUsage || !strings.Contains(fmt.Sprint(err), test.want) || len(fake.Requests()) != 0 {
			t.Fatalf("%s was not refused before any request: %v %v", test.args, err, fake.Requests())
		}
	}
	if result := executeImport(t, base, "people", "get", "I1", "--keys", "backlinks", "--backlinks"); len(result) != 1 {
		t.Fatal("a requested section could not be selected", result)
	}
}
