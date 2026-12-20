package cli

import (
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestImportEvidenceCompareLive(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	bundle, _ := importFixture(t, rootsmagicfake.TreeShareSupportingFixture)
	fake.Seed(t, "media",
		resource.Object{"handle": "exact", "gramps_id": "O1", "desc": "Example parish register", "path": "stored-image",
			"attribute_list": []any{
				map[string]any{"type": "RootsMagic TreeShare anID", "value": "opaque-media-key"},
				map[string]any{"type": "Provenance", "value": "Archive scan"},
			},
			"note_list": []any{"transcript"}},
		resource.Object{"handle": "other", "gramps_id": "O2", "path": "page.jpg"},
		resource.Object{"handle": "conflict", "gramps_id": "O4", "path": "new-name",
			"attribute_list": []any{
				map[string]any{"type": "Original filename", "value": "page.jpg"},
				map[string]any{"type": "RootsMagic TreeShare anID", "value": "different-key"},
			}},
		resource.Object{"handle": "renamed", "gramps_id": "O5", "path": "renamed.dat", "checksum": "6815e3d26658a13c2f075acadf5a2641"},
		resource.Object{"handle": "unrelated", "gramps_id": "O3", "path": "unrelated.jpg"},
	)
	fake.Seed(t, "notes", resource.Object{"handle": "transcript", "gramps_id": "N1", "type": "Transcript", "text": map[string]any{"string": "Examined entry"}})
	fake.Seed(t, "sources", resource.Object{"handle": "register", "gramps_id": "S1", "title": "Example parish registers"})
	fake.Seed(t, "citations", resource.Object{"handle": "entry", "gramps_id": "C1", "source_handle": "register", "page": "Page 12, entry 3",
		"media_list": []any{map[string]any{"ref": "exact"}}, "note_list": []any{"transcript"}})
	fake.Seed(t, "events", resource.Object{"handle": "baptism", "gramps_id": "E1", "type": "Baptism", "citation_list": []any{"entry"}})
	fake.SeedFile(t, "exact", []byte("original evidence"))
	fake.SeedFile(t, "other", []byte("different evidence"))
	fake.SeedFile(t, "conflict", []byte("original evidence"))
	fake.SeedFile(t, "renamed", []byte("original evidence"))
	fake.SeedFile(t, "unrelated", []byte("original evidence"))
	report := executeImport(t, base, "import", "evidence", bundle, "--compare-live")
	image := findEvidenceEntry(t, report.Obj("live")["images"], "ref", "media:40")
	exact := findEvidenceEntry(t, image["candidates"], "handle", "exact")
	renamed := findEvidenceEntry(t, image["candidates"], "handle", "renamed")
	if renamed.Str("bytes") != "exact_bytes" {
		t.Fatal("renamed file not found through native checksum", renamed)
	}
	other := findEvidenceEntry(t, image["candidates"], "handle", "other")
	if image.Str("status") != "multiple_candidates" || exact.Str("bytes") != "exact_bytes" || other.Str("bytes") != "different_bytes" {
		t.Fatalf("unexpected comparison: %v", image)
	}
	if exact.Str("title") != "Example parish register" || exact.Str("provenance") != "Archive scan" ||
		exact.Obj("media_choice").Str("ref") != "exact" || other.Obj("media_choice") != nil {
		t.Fatalf("unexpected media context or choice: %v", image)
	}
	conflict := findEvidenceEntry(t, image["candidates"], "handle", "conflict")
	if conflict.Str("bytes") != "exact_bytes" || conflict["identity_conflict"] != true || conflict.Obj("media_choice") != nil {
		t.Fatalf("equal bytes did not preserve the distinct external identity: %v", conflict)
	}
	citation := findEvidenceEntry(t, exact["citations"], "gramps_id", "C1")
	if citation.Str("page") != "Page 12, entry 3" || citation.Obj("source").Str("gramps_id") != "S1" ||
		findEvidenceEntry(t, citation["transcripts"], "gramps_id", "N1") == nil ||
		findEvidenceEntry(t, exact["transcripts"], "gramps_id", "N1") == nil {
		t.Fatalf("missing evidence context: %v", exact)
	}
	owner := findEvidenceEntry(t, exact["owners"], "gramps_id", "E1")
	via, _, err := owner.HandlesField("via")
	if err != nil || !slices.Equal(via, []string{"citations/entry"}) {
		t.Fatalf("missing owner context: %v", owner)
	}
	for _, req := range fake.Requests() {
		if req.Path == "/api/media/unrelated/file" || req.Method != "GET" {
			t.Fatalf("unexpected live comparison request: %+v", req)
		}
	}
}

func findEvidenceEntry(t *testing.T, list any, field, value string) resource.Object {
	t.Helper()
	for _, item := range resource.List(list) {
		if item.Str(field) == value {
			return item
		}
	}
	t.Fatalf("missing %s %s in %v", field, value, list)
	return nil
}
