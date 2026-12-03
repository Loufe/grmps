package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyEventAttachmentKeepsExistingRoleUnlessSpecified(t *testing.T) {
	server, base := findingServer(t)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Marriage"}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","event_ref_list":[]}`)
	server.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","event_ref_list":[{"ref":"e1","role":"Primary","note_list":["n"]}]}`)
	server.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"Research","text":{"string":"A note"}}`)
	for _, family := range []string{"F2", "F1", "F1"} {
		value := familyEventCommand(t, base, "", "events", "attach", "E1", "--to", "family:"+family)
		if len(resource.List(value["warnings"])) != 0 {
			t.Fatal(value)
		}
	}
	requests := len(mutations(server.Requests()))
	if requests != 1 || resource.List(server.Record(resource.Families, "f1")["event_ref_list"])[0].Str("role") != "Family" {
		t.Fatal("default attach changed an existing role or did not use Family for a new link", requests)
	}
	attach := []string{"events", "attach", "E1", "--to", "family:F1", "--role", "Primary"}
	start := len(server.Requests())
	preview := familyEventCommand(t, base, "", append(slices.Clone(attach), "--dry-run")...)
	if len(mutations(server.Requests()[start:])) != 0 {
		t.Fatal("preview sent writes")
	}
	receipt := familyEventCommand(t, base, "", attach...)
	for _, value := range []resource.Object{preview, receipt} {
		warnings := resource.List(value["warnings"])
		if len(warnings) != 1 || warnings[0].Str("code") != resource.FamilyEventLinkRepeated || warnings[0].Obj("record").Str("gramps_id") != "F1" || warnings[0].Str("event_handle") != "e1" {
			t.Fatal(value)
		}
	}
	if receipt["verified"] != true || len(mutations(server.Requests())) != 2 {
		t.Fatal("warning changed outcome", receipt)
	}
	retry := familyEventCommand(t, base, "", attach...)
	if len(resource.List(retry["warnings"])) != 0 || retry.Str("outcome") != "unchanged" || len(mutations(server.Requests())) != 2 {
		t.Fatal("existing pair warned or dispatched again", retry)
	}
	for _, args := range [][]string{
		{"events", "attach", "E1", "--to", "family:F1"},
		{"events", "attach", "E1", "--to", "family:F2", "--role", ""},
	} {
		if _, _, err := execute(t, "", append(slices.Clone(base), args...)...); err == nil || len(mutations(server.Requests())) != 2 {
			t.Fatal("ambiguous or empty role dispatched a write", args, err)
		}
	}
}

func TestRepeatedFamilyEventLinkInDirectEditsAndSavedPlans(t *testing.T) {
	server, base := findingServer(t)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Marriage"}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","event_ref_list":[{"ref":"e1","role":"Family"}]}`)
	server.SeedJSON(t, "families", `{"handle":"f2","gramps_id":"F2","event_ref_list":[{"ref":"e1","role":"Family"}]}`)

	edit := []string{"families", "edit", "F1", "--set", `event_ref_list=[{"ref":"E1","role":"Family"},{"ref":"E1","role":"Primary"}]`}
	for _, args := range [][]string{append(slices.Clone(edit), "--dry-run"), edit} {
		if value := familyEventCommand(t, base, "", args...); len(resource.List(value["warnings"])) != 1 {
			t.Fatal(value)
		}
	}
	unrelated := familyEventCommand(t, base, "", "families", "edit", "F1", "--set", "private=true")
	if len(resource.List(unrelated["warnings"])) != 0 {
		t.Fatal("unrelated edit warned", unrelated)
	}

	file := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"event","ref":"E1","event_links":[{"to":"family:F2","input":{"role":"Primary"}}]}]}`
	for _, value := range []resource.Object{
		familyEventCommand(t, base, input, "reconcile", "prepare", "--input", "@-", "--output", file),
		familyEventCommand(t, base, "", "reconcile", "apply", file, "--dry-run"),
		familyEventCommand(t, base, "", "reconcile", "apply", file),
	} {
		if warnings := resource.List(value["warnings"]); len(warnings) != 1 || warnings[0].Obj("record").Str("gramps_id") != "F2" {
			t.Fatal(value)
		}
	}
	storedPlan, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(storedPlan), resource.FamilyEventLinkRepeated) {
		t.Fatal("the plan stored the advisory warning")
	}
}

func TestRepeatedFamilyEventAuditCannotBeHiddenByAcceptance(t *testing.T) {
	server, base := findingServer(t)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Marriage"}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","event_ref_list":[{"ref":"e1","role":"Primary"},{"ref":"e1","role":"Family"}]}`)
	scope := []string{"--subject", "family:F1", "--rule", resource.FamilyEventLinkRepeated}
	run := append([]string{"audit", "run"}, scope...)
	findings := resource.List(familyEventCommand(t, base, "", run...)["records"])
	if len(findings) != 1 {
		t.Fatal(findings)
	}
	file := filepath.Join(t.TempDir(), "accepted.json")
	ref := resource.List(findings[0]["records"])[0]
	review := fmt.Sprintf(`{"accepted":[{"id":%q,"rule":%q,"reason":"Still shown","records":[{"type":"family","handle":"f1","record_hash":%q}]}]}`,
		findings[0].Str("id"), resource.FamilyEventLinkRepeated, ref.Str("record_hash"))
	if err := os.WriteFile(file, []byte(review), 0o600); err != nil {
		t.Fatal(err)
	}
	out := familyEventCommand(t, base, "", append(run, "--accepted", file)...)
	if out.Str("total") != "1" || out.Obj("acceptance").Str("accepted") != "0" {
		t.Fatal(out)
	}
	accept := append([]string{"audit", "accept", findings[0].Str("id"), "--file", file, "--reason", "Still shown"}, scope...)
	if _, _, err := execute(t, "", append(slices.Clone(base), accept...)...); err == nil || !strings.Contains(err.Error(), "stay visible") {
		t.Fatal(err)
	}
}

func TestMCPFamilyEventWarningsSurvivePreviewAndStoredReceipt(t *testing.T) {
	t.Parallel()
	server, session := connectMCP(t)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Marriage"}`)
	server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","event_ref_list":[{"ref":"e1","role":"Family"}]}`)
	args := []string{"events", "attach", "E1", "--to", "family:F1", "--role", "Primary"}
	for _, dry := range []bool{true, false} {
		out, failed := callTool(t, session, "gramps_write", map[string]any{"args": args, "dry_run": dry})
		if failed || !strings.Contains(out, `"event_handle":"e1"`) || !strings.Contains(out, resource.FamilyEventLinkRepeated) {
			t.Fatal(out, failed)
		}
	}
}

func familyEventCommand(t *testing.T, base []string, input string, args ...string) resource.Object {
	t.Helper()
	out, _, err := execute(t, input, append(slices.Clone(base), args...)...)
	var value resource.Object
	if err != nil {
		t.Fatal(args, err)
	}
	if err := jsoninput.Decode([]byte(out), &value); err != nil {
		t.Fatal(args, err, out)
	}
	return value
}
