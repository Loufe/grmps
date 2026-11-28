package contract_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeMediaMetadataReviewContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	source := s.written(t, "", "sources", "create", "--title", "Synthetic collection", "--publication", "Published 1900; source-wide metadata only")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "Archive call number MS/ABC, page 12, entry 8", "--set", "date=1900")
	file := filepath.Join(t.TempDir(), "original.txt")
	if err := os.WriteFile(file, []byte("Synthetic represented record, year 1900."), 0600); err != nil {
		t.Fatal(err)
	}
	media := s.written(t, "", "media", "upload", file, "--title", "Later copy of the 1900 record", "--to", "citation:"+citation.Str("handle"))
	otherFile := filepath.Join(t.TempDir(), "other.txt")
	if err := os.WriteFile(otherFile, []byte("Another source-wide image, unrelated to this citation."), 0600); err != nil {
		t.Fatal(err)
	}
	other := s.written(t, "", "media", "upload", otherFile, "--title", "Other source-wide original", "--to", "source:"+source.Str("handle"))
	before, err := resource.FingerprintTree(t.Context(), s.client)
	if err != nil {
		t.Fatal(err)
	}
	result := s.command(t, "", "audit", "run", "--subject", "citation:"+citation.Str("handle"), "--rule", "media-metadata-review")
	findings := resource.List(result["records"])
	if result["complete"] != true || result["scope_complete"] != true || len(findings) != 1 || !slices.Equal(resource.HandleValues(findings[0].Obj("details"), "missing"), []string{"date"}) {
		t.Fatal("native citation scope missed the media date or included unrelated source-wide metadata", result)
	}
	for _, ref := range resource.List(findings[0]["records"]) {
		if ref.Str("handle") == other.Str("handle") || ref.Str("record_hash") == "" {
			t.Fatal("unrelated image borrowed or evidence context hash lost", result)
		}
	}
	after, err := resource.FingerprintTree(t.Context(), s.client)
	if err != nil || before.SHA256 != after.SHA256 || before.Transaction != after.Transaction {
		t.Fatal("native metadata review changed the tree", before, after, err)
	}
	// An explicit source scope intentionally includes its own images and its
	// citations' images, while a media scope never selects a source's others.
	allSource := s.command(t, "", "audit", "run", "--source", source.Str("handle"), "--rule", "media-metadata-review")
	if allSource.Str("total") != "2" {
		t.Fatal("explicit source scope lost one of its original evidence images", allSource)
	}
	s.command(t, "", "media", "edit", media.Str("handle"), "--attribute", "Date qualification=Date of this later copy is unknown; the represented record date is separate.", "--attribute", "Represented record date=1900")
	storedBefore := s.stored(t, resource.Media, media.Str("handle"))
	qualified := s.command(t, "", "audit", "run", "--subject", "media:"+media.Str("handle"), "--rule", "media-metadata-review")
	if qualified.Str("total") != "0" || dates.DateText(storedBefore.Obj("date")) != "" || !reflect.DeepEqual(storedBefore, s.stored(t, resource.Media, media.Str("handle"))) {
		t.Fatal("unknown native copy date was rejected, inferred or mutated", qualified, storedBefore)
	}
	s.command(t, "", "media", "edit", media.Str("handle"), "--remove-attribute", resource.OriginalFilenameAttribute)
	missingFilename := s.command(t, "", "audit", "run", "--subject", "media:"+media.Str("handle"), "--rule", "media-metadata-review")
	rows := resource.List(missingFilename["records"])
	if len(rows) != 1 || !slices.Equal(resource.HandleValues(rows[0].Obj("details"), "missing"), []string{"original_filename"}) {
		t.Fatal("native storage path was mistaken for an original filename", missingFilename)
	}
	s.command(t, "", "notes", "create", "--type", "Research", "--text", "Original filename is unknown. Provenance: private original supplied by family; no public record URL exists.", "--to", "media:"+media.Str("handle"))
	if documented := s.command(t, "", "audit", "run", "--subject", "media:"+media.Str("handle"), "--rule", "media-metadata-review"); documented.Str("total") != "0" {
		t.Fatal("explicit unknown filename/private provenance required an invented URL", documented)
	}
}
