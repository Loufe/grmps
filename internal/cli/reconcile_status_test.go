package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestSavedStatusRequiresNoSessionRequestOrPlanMutation(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	path := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","key":"s","input":{"title":"PRIVATE TITLE"}},{"type":"citation","input":{"source_handle":"$s"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	out, diagnostic, err := execute(t, "", "--config", filepath.Join(t.TempDir(), "no-session.json"), "--url", "invalid", "reconcile", "status", path)
	var status resource.Object
	if err != nil || diagnostic != "" || jsoninput.Decode([]byte(out), &status) != nil || status.Str("next_phase") != "records" || status.Str("remaining") != "2" || status["live_checked"] != false || status["complete"] != false || status.Obj("remaining_by_type").Str("sources") != "1" || status.Obj("next_record").Str("step") != "1" {
		t.Fatal("offline status was inaccurate or required a login", out, diagnostic, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || len(fake.Requests()) != start || strings.Contains(out, "PRIVATE TITLE") || strings.Contains(out, `"records":`) {
		t.Fatal("status exposed records, changed progress or contacted the server", out, err)
	}
}

func TestSavedStatusDistinguishesUncertainUploadsAndFinishedPlans(t *testing.T) {
	t.Parallel()
	plan := planmodel.Reconciliation{Steps: []planmodel.SavedStep{}, Families: []planmodel.SavedFamily{}, Uploads: []planmodel.SavedUpload{{Placeholder: "unidentified", Sent: true}, {Placeholder: "verified", Sent: true, Handle: "m1", Verified: true}}}
	status := reconcile.Status(plan)
	if status.NextPhase != reconcile.PhaseRecoveryRequired || status.Complete || status.Uploads.Verified != 1 || status.Uploads.Uncertain[0].Placeholder != "unidentified" {
		t.Fatal(status)
	}
	plan.Uploads[0].Handle, plan.Uploads[0].Verified = "m2", true
	status = reconcile.Status(plan)
	if !status.Complete || status.NextPhase != reconcile.PhaseComplete || status.LiveChecked {
		t.Fatal("saved completion was confused with a live audit", status)
	}
}

func TestSavedStatusTextExplainsPendingNativeOutcome(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "plan.json")
	input := `{"operations":[{"type":"source","input":{"title":"Example register"}}]}`
	if _, _, err := execute(t, input, append(base, "reconcile", "prepare", "--input", "@-", "--output", path)...); err != nil {
		t.Fatal(err)
	}
	plan, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	handle := plan.Steps[0].After.Str("handle")
	plan.Pending = &planmodel.PendingWrite{
		Target: planmodel.PendingTarget{Phase: planmodel.PendingRecords, Type: resource.Sources, Handle: handle},
		Outcome: planmodel.Single(planmodel.Record{Type: "source", Handle: handle, GrampsID: "S1",
			Outcome: planmodel.Uncertain}, "Inspect source S1 before applying the plan again."),
	}
	pending := filepath.Join(dir, "pending.json")
	if err := reconcile.Create(pending, plan); err != nil {
		t.Fatal(err)
	}
	start := len(fake.Requests())
	commandText(t, base, []string{"reconcile", "status", pending},
		"recovery required", "source S1 uncertain", "Inspect source S1 before applying the plan again.")
	if len(fake.Requests()) != start {
		t.Fatal("offline status contacted Gramps")
	}
}
