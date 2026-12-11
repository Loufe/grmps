package media

import (
	"context"
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/writetest"
	"github.com/Loufe/grmps/internal/write"
)

func TestMediaPlannersCombineAttachmentsAndRetainSnapshots(t *testing.T) {
	fake := grampsfake.New(t)
	fake.SeedJSON(t, "media", `{"handle":"m","gramps_id":"O1","desc":"scan","future":9007199254740993}`)
	fake.SeedJSON(t, "people", `{"handle":"p","gramps_id":"I1","media_list":[],"alternate_names":[{"type":"Birth Name","media_list":[]}],"future":9007199254740993,"literal":"new-media"}`)
	ctx := context.Background()
	refs := []string{"person:I1"}
	native := []planmodel.MediaLinkInput{{To: "person:I1", Input: resource.Object{"rect": []any{1, 2, 3, 4}}}}
	links, err := prepareMediaLinks(ctx, resource.NewLookup(fake.Client()), refs, native)
	if err != nil {
		t.Fatal(err)
	}
	direct, err := links.steps("m")
	if err != nil || len(direct) != 1 {
		t.Fatal(direct, err)
	}
	mutation, err := (write.MutationInput{Kind: resource.Media, Ref: "O1"}).PrepareRecord()
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := PlanSaved(ctx, resource.NewPlanningLookup(fake.Client()), planmodel.Operation{Type: "media", Ref: "O1", To: refs, MediaLinks: native}, mutation, nil)
	if err != nil || len(saved.Steps) != 1 || saved.RecordStep != -1 {
		t.Fatal(saved, err)
	}
	if !reflect.DeepEqual(direct[0].Before, saved.Steps[0].Before) || !reflect.DeepEqual(direct[0].After, saved.Steps[0].After) {
		t.Fatal("attachment plans differ", direct, saved)
	}
	after := direct[0].After
	link := resource.List(after["media_list"])[1]
	if link.Str("ref") != "m" || len(link["rect"].([]any)) != 4 || after.Str("future") != "9007199254740993" || after.Str("literal") != "new-media" {
		t.Fatal(after)
	}
	if len(resource.List(direct[0].Before["media_list"])) != 0 {
		t.Fatal("planned attachment mutated its guard", direct)
	}
	if _, err := prepareMediaLinks(ctx, resource.NewLookup(fake.Client()), []string{"person:I1/note_list"}, nil); err == nil {
		t.Fatal("accepted a non-media attachment path")
	}
	for _, request := range fake.Requests() {
		if request.Method != "GET" {
			t.Fatal("planning wrote", request)
		}
	}
}

func TestSavedUploadResolvesPreparedMetadataForEachPlan(t *testing.T) {
	upload := &planmodel.UploadInput{File: writetest.OriginalFile(t, "Original")}
	patch, err := resource.MutationPatch(resource.Media, resource.Object{"note_list": []any{"$note"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, handle := range []string{"n1", "n2"} {
		lookup := resource.NewPlanningLookup(nil)
		if err := lookup.RememberAlias(resource.Notes, "$note", resource.Object{"handle": handle}); err != nil {
			t.Fatal(err)
		}
		plan, _, err := planSavedUpload(t.Context(), lookup, upload, patch)
		if err != nil || !reflect.DeepEqual(plan.PlannedRecord()["note_list"], []any{handle}) {
			t.Fatal("upload did not resolve the note against the current plan", plan, err)
		}
	}
}
