package contract_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

func TestReconciliationMediaOrderContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	media := []resource.Object{}
	for i := range 3 {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("photo%d.txt", i))
		if err := os.WriteFile(path, fmt.Appendf(nil, "original photo %d", i), 0600); err != nil {
			t.Fatal(err)
		}
		media = append(media, s.written(t, "", "media", "upload", path))
	}
	input, _ := resource.Encode(resource.Object{"primary_name": map[string]any{"first_name": "Initial"}, "media_list": []any{map[string]any{"ref": media[0].Str("handle"), "private": true}, map[string]any{"ref": media[1].Str("handle")}}})
	person := s.written(t, string(input), "people", "create", "--input", "@-")
	father := person.Str("handle")
	operations := []planmodel.Operation{{Type: "person", Ref: father, Input: resource.Object{"primary_name": map[string]any{"first_name": "Imported"}}}, {Type: "family", Key: "family", Family: &planmodel.FamilyInput{Father: &father}}}
	plan, err := reconcile.Prepare(t.Context(), s.client, operations)
	if err != nil || len(plan.Steps) != 2 || plan.Steps[0].Type != resource.People {
		t.Fatal("fixture did not order person before family", err)
	}
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{{Type: resource.People, Before: plan.Steps[0].Before, After: plan.Steps[0].After}}); err != nil {
		t.Fatal(err)
	}
	// Apply saves the rendered snapshot of each completed step.
	plan.Completed, plan.Steps[0].Stored = 1, s.stored(t, resource.People, father)
	path := filepath.Join(t.TempDir(), "plan.json")
	savePlan(t, path, plan)
	before, _ := os.ReadFile(path)

	reorderGallery(t, s, person.Str("handle"))
	s.command(t, "", "reconcile", "check", path)
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("read-only gallery check changed the plan")
	}
	s.command(t, "", "reconcile", "apply", path)
	current := s.stored(t, resource.People, person.Str("handle"))
	refs := resource.List(current["media_list"])
	if refs[0].Str("ref") != media[1].Str("handle") || refs[1]["private"] != true || len(current["family_list"].([]any)) != 1 || current.Obj("primary_name").Str("first_name") != "Imported" {
		t.Fatal("completed gallery order was rejected or overwritten by family linking", current)
	}
	s.command(t, "", "reconcile", "check", path)
	checkPendingGalleryReconciliation(t, s, person.Str("handle"), media[2].Str("handle"))
	checkLostGalleryWriteRecovery(t, s, person.Str("handle"))
	current = s.stored(t, resource.People, person.Str("handle"))
	// A changed crop is substantive and must still stop a pending update
	// before any import write.
	cropped, err := reconcile.Prepare(t.Context(), s.client, []planmodel.Operation{{Type: "person", Ref: person.Str("handle"), Input: resource.Object{"primary_name": map[string]any{"first_name": "Cropped"}}}})
	if err != nil {
		t.Fatal(err)
	}
	croppedPath := filepath.Join(t.TempDir(), "cropped.json")
	savePlan(t, croppedPath, cropped)
	refs = resource.List(current["media_list"])
	refs[0]["rect"] = []any{1, 2, 90, 95}
	body, _ := resource.Encode(resource.Object{"media_list": current["media_list"]})
	s.command(t, string(body), "people", "edit", person.Str("handle"), "--input", "@-")
	before, _ = os.ReadFile(croppedPath)
	var out, diagnostic bytes.Buffer
	if err := cli.Run(t.Context(), "contract-test", append(slices.Clone(s.base), "reconcile", "apply", croppedPath), cli.Streams{Out: &out, Err: &diagnostic}, s.env); err == nil {
		t.Fatal("gallery comparison accepted a changed crop")
	}
	if after, _ := os.ReadFile(croppedPath); !bytes.Equal(before, after) {
		t.Fatal("substantive gallery conflict changed saved progress")
	}
	if s.stored(t, resource.People, person.Str("handle")).Obj("primary_name").Str("first_name") != "Committed" {
		t.Fatal("gallery conflict wrote the pending update")
	}
	checkSavedGalleryUploads(t, s, person.Str("handle"))
}

func reorderGallery(t *testing.T, s session, person string) resource.Object {
	t.Helper()
	current := s.stored(t, resource.People, person)
	refs := slices.Clone(current["media_list"].([]any))
	refs[0], refs[1] = refs[1], refs[0]
	body, _ := resource.Encode(resource.Object{"media_list": refs})
	s.command(t, string(body), "people", "edit", person, "--input", "@-")
	return s.stored(t, resource.People, person)
}

func checkPendingGalleryReconciliation(t *testing.T, s session, person, media string) {
	t.Helper()
	// A pending person update must preserve the newer gallery order while
	// adding its new media and the rest of its imported evidence.
	queued, err := reconcile.Prepare(t.Context(), s.client, []planmodel.Operation{{Type: "person", Ref: person, Input: resource.Object{"primary_name": map[string]any{"first_name": "Pending"}}}, {Type: "media", Ref: media, To: []string{"person:" + person}}})
	if err != nil {
		t.Fatal(err)
	}
	queuedPath := filepath.Join(t.TempDir(), "queued.json")
	savePlan(t, queuedPath, queued)
	live := reorderGallery(t, s, person)
	s.command(t, "", "reconcile", "check", queuedPath)
	s.command(t, "", "reconcile", "apply", queuedPath)
	current := s.stored(t, resource.People, person)
	refs := resource.List(current["media_list"])
	if len(refs) != 3 || refs[0].Str("ref") != resource.List(live["media_list"])[0].Str("ref") || refs[2].Str("ref") != media || refs[0]["private"] != true || current.Obj("primary_name").Str("first_name") != "Pending" {
		t.Fatal("pending update lost gallery order, metadata or new evidence", current)
	}
}

func checkLostGalleryWriteRecovery(t *testing.T, s session, person string) {
	t.Helper()
	// Recover an unrecorded person write after a later gallery reorder without
	// repeating the already committed update.
	lost, err := reconcile.Prepare(t.Context(), s.client, []planmodel.Operation{{Type: "person", Ref: person, Input: resource.Object{"primary_name": map[string]any{"first_name": "Committed"}}}})
	if err != nil {
		t.Fatal(err)
	}
	lostPath := filepath.Join(t.TempDir(), "lost.json")
	savePlan(t, lostPath, lost)
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{{Type: resource.People, Before: lost.Steps[0].Before, After: lost.Steps[0].After}}); err != nil {
		t.Fatal(err)
	}
	live := reorderGallery(t, s, person)
	s.command(t, "", "reconcile", "apply", lostPath)
	current := s.stored(t, resource.People, person)
	if live.Str("change") != current.Str("change") || current.Obj("primary_name").Str("first_name") != "Committed" || resource.List(current["media_list"])[0].Str("ref") != resource.List(live["media_list"])[0].Str("ref") {
		t.Fatal("lost response recovery repeated the write or lost gallery order", current)
	}
}

func checkSavedGalleryUploads(t *testing.T, s session, person string) {
	t.Helper()
	before := s.stored(t, resource.People, person)
	operations := []planmodel.Operation{}
	for i := range 2 {
		file := filepath.Join(t.TempDir(), fmt.Sprintf("saved%d.txt", i))
		if err := os.WriteFile(file, fmt.Appendf(nil, "Saved original %d", i), 0600); err != nil {
			t.Fatal(err)
		}
		link := resource.Object{}
		if i == 0 {
			link = resource.Object{"rect": []any{1, 2, 90, 95}, "private": true}
		}
		operations = append(operations, planmodel.Operation{Type: "media", Key: fmt.Sprintf("scan%d", i), Input: resource.Object{"desc": fmt.Sprintf("Saved original %d", i)}, Upload: &planmodel.UploadInput{File: file}, MediaLinks: []planmodel.MediaLinkInput{{To: "person:" + person, Input: link}}})
	}
	plan, err := reconcile.Prepare(t.Context(), s.client, operations)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "uploads.json")
	savePlan(t, path, plan)
	s.command(t, "", "reconcile", "apply", path)
	applied, err := reconcile.Load(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	refs := resource.List(s.stored(t, resource.People, person)["media_list"])
	existing := resource.List(before["media_list"])
	if len(refs) != len(existing)+2 || !reflect.DeepEqual(refs[:len(existing)], existing) {
		t.Fatal("saved uploads changed existing attachments", refs)
	}
	for i, key := range []string{"scan0", "scan1"} {
		if refs[len(existing)+i].Str("ref") != applied.Results[key].Handle || applied.Results[key].Handle == plan.Results[key].Handle {
			t.Fatal("saved upload placeholder was not bound", applied.Results, refs)
		}
	}
	crop, err := resource.EncodeText(refs[len(existing)]["rect"])
	if err != nil || crop != "[1,2,90,95]" || refs[len(existing)]["private"] != true {
		t.Fatal("saved upload lost native link metadata", refs, err)
	}
	if result := s.command(t, "", "reconcile", "apply", path); result.Str("outcome") != "unchanged" {
		t.Fatal("saved upload resume repeated writes", result)
	}
}
