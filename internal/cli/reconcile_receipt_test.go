package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconcileUploadDigestFailureKeepsAffectedMediaAndExitCode(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/file") {
			http.Error(w, "original verification unavailable", http.StatusForbidden)
			return
		}
		next(w, r)
	})
	file := filepath.Join(t.TempDir(), "scan.txt")
	if err := os.WriteFile(file, []byte("synthetic original scan"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	input := fmt.Sprintf(`{"operations":[{"type":"media","key":"scan","upload":{"file":%q}}]}`, file)
	if _, _, err := execute(t, input, append(slices.Clone(base), "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(slices.Clone(base), "reconcile", "apply", path)...)
	var receipt resource.Object
	if ExitCode(err) != ExitUncertain || jsoninput.Decode([]byte(out), &receipt) != nil || receipt.Str("outcome") != "uncertain" || receipt["verified"] != false {
		t.Fatal("digest failure lost write outcome", out, err)
	}
	media := fake.Records(resource.Media)
	affected := resource.List(receipt["affected"])
	if len(media) != 1 || len(affected) != 1 || affected[0].Str("handle") != media[0].Str("handle") || affected[0].Str("outcome") != "uncertain" || affected[0]["verified"] != false {
		t.Fatal("committed media identity lost", media, affected)
	}
}

func TestReconcileFailureKeepsProgressAndHidesPlanUnlessRequested(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Register"}`)
	path := filepath.Join(t.TempDir(), "plan.json")
	private := "PRIVATE SNAPSHOT " + strings.Repeat("evidence ", 2000)
	body, _ := resource.Encode(resource.Object{"operations": []planmodel.Operation{
		{Type: "citation", Input: resource.Object{"source_handle": "S1"}},
		{Type: "note", Input: resource.Object{"text": map[string]any{"string": private}}},
	}})
	if _, _, err := execute(t, string(body), append(slices.Clone(base), "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	plan.Uploads = []planmodel.SavedUpload{{Placeholder: "original", File: filepath.Join(t.TempDir(), "private-file.jpg"), SHA256: strings.Repeat("a", 64), Bytes: 1, MIME: "image/jpeg"}}
	savePlan(t, path, plan)
	saved, _ := os.ReadFile(path)
	changed := fake.Record(resource.Sources, "s")
	changed["title"] = "External edit"
	fake.Seed(t, "sources", changed)
	for _, mode := range []string{"summary", "diff", "record"} {
		out, diagnostic, err := execute(t, "", append(slices.Clone(base), "reconcile", "apply", path, "--result", mode, "--error-format", "json")...)
		var receipt resource.Object
		decodeErr := jsoninput.Decode([]byte(out), &receipt)
		details := receipt.Obj("details")
		if err == nil || decodeErr != nil || receipt.Str("outcome") != "unchanged" || receipt["verified"] != false || details.Str("plan") != path || details.Str("completed") != "0" || details.Str("total") != "2" || details.Obj("uploads").Str("remaining") != "1" || len(receipt["recovery"].([]any)) == 0 {
			t.Fatal("failure lost saved progress or recovery", receipt, err)
		}
		if mode == "record" {
			if !strings.Contains(out, private) || details.Obj("saved_plan").Obj("progress")["steps"] == nil {
				t.Fatal("full-record failure omitted the saved plan", out)
			}
		} else if strings.Contains(out+diagnostic, "PRIVATE SNAPSHOT") || strings.Contains(out+diagnostic, "private-file.jpg") || details["results"] != nil || len(out) > 2000 {
			t.Fatal("failure receipt embedded full snapshots or mappings", out)
		}
	}
	out, _, err := execute(t, "", append(slices.Clone(base), "reconcile", "apply", path, "--format", "text")...)
	if err == nil || !strings.Contains(out, "Recovery (") || !strings.Contains(out, "Plan:") || !strings.Contains(out, "Next phase:") || strings.Contains(out, private) {
		t.Fatal("failure lost saved progress or exposed a snapshot", out, err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(saved, after) || len(mutations(fake.Requests())) != 0 {
		t.Fatal("failed preflight changed the tree or saved progress")
	}
}
