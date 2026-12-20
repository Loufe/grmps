package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestReconcileVerifyEvidenceReadsAppliedPlan(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	path := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[
		{"type":"source","key":"register","input":{"title":"Parish register"}},
		{"type":"citation","input":{"source_handle":"$register","page":"Entry 5"},"to":["person:$subject"]},
		{"type":"person","key":"subject","input":{"primary_name":{"first_name":"Maria"}}}
	]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	verify := append(slices.Clone(base), "reconcile", "verify", path, "--evidence")
	if _, _, err := execute(t, "", verify...); err == nil {
		t.Fatal("verification accepted a pending plan")
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path, "--batch-size", "1")...); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	index := len(fake.Requests())
	out, _, err := execute(t, "", verify...)
	if err != nil || !strings.Contains(out, `"verified":true`) {
		t.Fatalf("verification failed: %s %v", out, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || len(mutations(fake.Requests()[index:])) != 0 {
		t.Fatal("verification changed the plan or tree", err)
	}
}

func TestVerifyEvidenceMediaReceiptAndChanges(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	dir := t.TempDir()
	file, path := filepath.Join(dir, "register.txt"), filepath.Join(dir, "plan.json")
	if err := os.WriteFile(file, []byte("register"), 0600); err != nil {
		t.Fatal(err)
	}
	input := fmt.Sprintf(`{"operations":[
 {"type":"source","key":"source","input":{"title":"Town register"}},
 {"type":"citation","key":"entry","input":{"source_handle":"$source","page":"Entry 1"}},
 {"type":"media","key":"file","upload":{"file":%q},"to":["citation:$entry"],"input":{"desc":"Town register, entry 1","attribute_list":[{"type":"Original filename","value":"register.txt"},{"type":"Provenance","value":"archive copy"}]}}
 ]}`, file)
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err != nil {
		t.Fatal(err)
	}
	verify := append(slices.Clone(base), "reconcile", "verify", path, "--evidence")
	start := len(fake.Requests())
	out, _, err := execute(t, "", verify...)
	if err != nil || !strings.Contains(out, "historical digest receipt") {
		t.Fatal(out, err)
	}
	for _, req := range fake.Requests()[start:] {
		if strings.HasSuffix(req.Path, "/file") {
			t.Fatal("unexpected repeat download")
		}
	}
	out, _, err = execute(t, "", append(verify, "--rehash")...)
	if err != nil || !strings.Contains(out, "live digest verified") {
		t.Fatal(out, err)
	}
	citation := fake.Records(resource.Citations)[0]
	citation["page"] = ""
	fake.Seed(t, "citations", citation)
	out, _, err = execute(t, "", verify...)
	if err == nil || !strings.Contains(out, "source and locator") || !strings.Contains(out, "changed since apply") {
		t.Fatal(out, err)
	}
}

func TestVerifyEvidenceReadsRelativesOutsidePlan(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"parent","gramps_id":"I1","family_list":["family"]}`)
	fake.SeedJSON(t, "people", `{"handle":"child","gramps_id":"I2","parent_family_list":["family"]}`)
	fake.SeedJSON(t, "families", `{"handle":"family","gramps_id":"F1","father_handle":"parent","child_ref_list":[{"ref":"child"}]}`)
	for _, target := range []string{"family:F1", "person:I2"} {
		path := filepath.Join(t.TempDir(), "plan.json")
		input := fmt.Sprintf(`{"operations":[{"type":"note","input":{"text":{"string":"Register entry"}},"to":[%q]}]}`, target)
		if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
			t.Fatal(err)
		}
		if _, _, err := execute(t, "", append(base, "reconcile", "apply", path)...); err != nil {
			t.Fatal(err)
		}
		if out, _, err := execute(t, "", append(base, "reconcile", "verify", path, "--evidence")...); err != nil {
			t.Errorf("%s: %s %v", target, out, err)
		}
	}
}
