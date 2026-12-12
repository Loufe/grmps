package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReadManyExpandsReferenceFilesAndStdinInOrder(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	for i := range 3 {
		fake.Seed(t, "sources", resource.Object{"handle": "s" + string(rune('0'+i)), "gramps_id": "S" + string(rune('0'+i)), "title": "Title " + string(rune('0'+i))})
	}
	list := filepath.Join(t.TempDir(), "ids.txt")
	if err := os.WriteFile(list, []byte("# selected sources\nS2 S0\n\n  handle:s1 # trailing comment S9\nS2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "S1\n", append(base, "sources", "get", "S0", "@"+list, "@-", "--keys", "title")...)
	if err != nil {
		t.Fatal(err)
	}
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	titles := []string{}
	for _, record := range resource.List(result["records"]) {
		titles = append(titles, record.Str("title"))
	}
	if strings.Join(titles, ",") != "Title 0,Title 2,Title 0,Title 1,Title 2,Title 1" || result.Str("total") != "6" {
		t.Fatal("reference lists changed order, repeats or comments", titles, result)
	}
	empty := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(empty, []byte("# nothing selected\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"@" + empty}, {"@-", "@-"}, {"@"}, {"@" + filepath.Join(t.TempDir(), "missing")}} {
		start := len(fake.Requests())
		if out, _, err := execute(t, "S1", append(append(base, "sources", "get"), args...)...); err == nil || out != "" || len(fake.Requests()) != start {
			t.Fatal("invalid reference list was accepted or read records", args, out, err)
		}
	}
}

func TestAuditSubjectsAcceptReferenceFiles(t *testing.T) {
	t.Parallel()
	fake, base := auditServer(t, false)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","primary_name":{"first_name":"Anne*"}}`)
	list := filepath.Join(t.TempDir(), "subjects.txt")
	if err := os.WriteFile(list, []byte("person:I1 # marked name\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "@"+list)...)
	if err != nil || !strings.Contains(out, `"person-name-marker"`) {
		t.Fatal("subject file was not inspected", out, err)
	}
}

func TestSavePublishesNewPrivateFileAndPrintsReceipt(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	path := filepath.Join(t.TempDir(), "source.json")
	out, _, err := execute(t, "", append(base, "sources", "get", "S1", "--jq", ".title", "--save", path)...)
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil || string(data) != "\"Register\"\n" {
		t.Fatal("saved output differs from formatted stdout", string(data), readErr)
	}
	sum := sha256.Sum256(data)
	var receipt resource.Object
	if err := jsoninput.Decode([]byte(out), &receipt); err != nil || receipt.Str("saved") != path || receipt.Str("bytes") != "11" || receipt.Str("sha256") != hex.EncodeToString(sum[:]) {
		t.Fatal("receipt does not describe the saved bytes", out, err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatal("saved output is not private", info, err)
	}
	start := len(fake.Requests())
	if out, _, err := execute(t, "", append(base, "sources", "get", "S1", "--save", path)...); err == nil || out != "" || len(fake.Requests()) != start || !strings.Contains(err.Error(), "already exists") {
		t.Fatal("existing destination was overwritten or read records", out, err)
	}
	if data, _ := os.ReadFile(path); string(data) != "\"Register\"\n" {
		t.Fatal("refused save changed the existing file")
	}
	if _, _, err := execute(t, "", append(base, "sources", "get", "S1", "--save", filepath.Join(t.TempDir(), "absent", "out.json"))...); err == nil || len(fake.Requests()) != start {
		t.Fatal("missing directory was not rejected before reading", err)
	}
}

func TestSaveFilesystemFailuresAreNotUsageErrors(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Register"}`)
	existing := filepath.Join(t.TempDir(), "existing.json")
	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, path, code string
		exit             int
	}{
		{"existing destination", existing, "invalid_input", ExitUsage},
		{"missing directory", filepath.Join(t.TempDir(), "absent", "out.json"), "filesystem", ExitFailure},
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		readOnly := t.TempDir()
		if err := os.Chmod(readOnly, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(readOnly, 0o700) })
		cases = append(cases, struct {
			name, path, code string
			exit             int
		}{"read-only directory", filepath.Join(readOnly, "out.json"), "filesystem", ExitFailure})
	}
	for _, tc := range cases {
		_, diagnostic, err := execute(t, "", append(base, "sources", "get", "S1", "--save", tc.path, "--error-format", "json")...)
		var report resource.Object
		if err == nil || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != tc.code || ExitCode(err) != tc.exit {
			t.Fatal(tc.name, ExitCode(err), diagnostic, err)
		}
	}
}

func TestSaveKeepsWriteSummariesAndSkipsEmptyFailures(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Original"}`)
	path := filepath.Join(t.TempDir(), "write.json")
	out, _, err := execute(t, "", append(base, "sources", "edit", "S1", "--set", "title=Changed", "--save", path)...)
	if err != nil || !strings.Contains(out, `"saved"`) {
		t.Fatal(out, err)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"outcome":"updated"`) || !strings.Contains(string(data), `"verified":true`) {
		t.Fatal("write summary was not saved", string(data))
	}
	failed := filepath.Join(t.TempDir(), "failed.json")
	if out, _, err := execute(t, "", append(base, "sources", "get", "S9", "--save", failed)...); err == nil || out != "" {
		t.Fatal("failed read printed a receipt", out, err)
	}
	if _, err := os.Lstat(failed); !os.IsNotExist(err) {
		t.Fatal("failed read without output created a file", err)
	}
}

func TestSaveFailuresTakePrecedenceOverJQPredicate(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", grampsfake.Token)
	for _, tc := range []struct {
		name, diagnostic, contents string
		existing, closed           bool
		cause                      error
	}{
		{"publication; open stdout", "printed it instead", "existing", true, false, os.ErrExist},
		{"publication; closed stdout", "captured output", "existing", true, true, os.ErrExist},
		{"receipt; closed stdout", "receipt could not be printed", "false\n", false, true, syscall.EPIPE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "status.json")
			server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, _ *http.Request) {
				if tc.existing {
					testcheck.Check(t).Error(os.WriteFile(path, []byte(tc.contents), 0600))
				}
				w.Header().Set("X-Total-Count", "0")
				testcheck.Check(t).Result(fmt.Fprint(w, "[]"))
			}))
			defer server.Close()
			args := []string{"--url", server.URL, "--error-format", "json", "notes", "list", "--jq", "false", "-e", "--save", path}
			var stdout, diagnostic bytes.Buffer
			var writer io.Writer = &stdout
			if tc.closed {
				writer = closedStdoutReader{}
			}
			err := Run(t.Context(), "test", args, Streams{Out: writer, Err: &diagnostic}, environment(t))
			if !errors.Is(err, tc.cause) || ExitCode(err) != ExitStatusFailure || !strings.Contains(diagnostic.String(), tc.diagnostic) {
				t.Fatalf("exit %d, diagnostic %s: %v", ExitCode(err), diagnostic.String(), err)
			}
			var report resource.Object
			if jsoninput.Decode(diagnostic.Bytes(), &report) != nil || report.Obj("error").Str("code") != "output" {
				t.Fatal("error category", diagnostic.String())
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != tc.contents {
				t.Fatal("incorrect file contents", string(data), err)
			}
			if !tc.closed && stdout.String() != "false\n" {
				t.Fatal("filtered bytes were not replayed", stdout.String())
			}
		})
	}
}
