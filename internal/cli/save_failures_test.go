package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestSaveFailuresRetainCompletedWriteAndCapturedOutput(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"publication", "receipt", "both"} {
		for _, mode := range []string{"summary", "record", "filtered"} {
			t.Run(failure+"/"+mode, func(t *testing.T) {
				fake, base := recordServer(t)
				directory := t.TempDir()
				path := filepath.Join(directory, "output.json")
				if failure != "receipt" {
					fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
						next(w, r)
						if r.Method == "POST" && r.URL.Path == "/api/sources/" {
							if err := os.WriteFile(path, []byte("earlier output"), 0600); err != nil {
								t.Error(err)
							}
						}
					})
				}
				args := append(slices.Clone(base), "sources", "create", "--set", "title=Synthetic register", "--save", path, "--error-format", "json")
				switch mode {
				case "record":
					args = append(args, "--result", "record")
				case "filtered":
					args = append(args, "--jq", `"filtered"`)
				}
				var diagnostic, output bytes.Buffer
				var stdout io.Writer = &output
				if failure != "publication" {
					stdout = brokenOutput{}
				}
				err := Run(t.Context(), "test", args, Streams{Out: stdout, Err: &diagnostic}, environment(t))
				report := assertCompletedSaveWrite(t, fake, &diagnostic, err)
				if failure != "publication" && !errors.Is(err, io.ErrClosedPipe) {
					t.Fatal("stdout error cause lost", err)
				}
				data, readErr := os.ReadFile(path)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if failure != "receipt" && string(data) != "earlier output" {
					t.Fatal("concurrent destination overwritten", string(data))
				}
				switch failure {
				case "publication":
					data = output.Bytes()
				case "both":
					captures, err := filepath.Glob(filepath.Join(directory, ".grmps-*"))
					if err != nil || len(captures) != 1 || !strings.Contains(report.Obj("error").Str("message"), captures[0]) {
						t.Fatal("failed replay lost recovery file", captures, diagnostic.String(), err)
					}
					data, readErr = os.ReadFile(captures[0])
					if readErr != nil {
						t.Fatal(readErr)
					}
				}
				assertCapturedSaveOutput(t, mode, data)
				if failure != "both" {
					entries, err := os.ReadDir(directory)
					if err != nil || len(entries) != 1 {
						t.Fatal("temporary capture leaked", entries, err)
					}
				}
			})
		}
	}
}

// assertCompletedSaveWrite returns the decoded report, whose messages hold
// paths as written rather than JSON-escaped.
func assertCompletedSaveWrite(t *testing.T, fake *grampsfake.Server, diagnostic *bytes.Buffer, err error) resource.Object {
	t.Helper()
	var report resource.Object
	if ExitCode(err) != ExitFailure || jsoninput.Decode(diagnostic.Bytes(), &report) != nil || report.Obj("error").Str("code") != "output" || report["execution_completed"] != true || report.Str("outcome") != "created" || report["verified"] != true || len(fake.Records(resource.Sources)) != 1 {
		t.Fatal("completed write was obscured", diagnostic.String(), err)
	}
	affected := resource.List(report["affected"])
	recovery, _ := report["recovery"].([]any)
	if len(affected) != 1 || affected[0].Str("handle") != fake.Records(resource.Sources)[0].Str("handle") || len(recovery) == 0 {
		t.Fatal("write identity or recovery missing", report)
	}
	return report
}

func assertCapturedSaveOutput(t *testing.T, mode string, data []byte) {
	t.Helper()
	if mode == "filtered" && string(data) != "\"filtered\"\n" || mode == "record" && !strings.Contains(string(data), "Synthetic register") || mode == "summary" && !strings.Contains(string(data), `"outcome":"created"`) {
		t.Fatal("useful captured output lost", string(data))
	}
}
