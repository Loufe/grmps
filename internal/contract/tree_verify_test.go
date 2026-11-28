package contract_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestVerificationAndMissingMediaContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Chronology fixture")
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1900-01-01", "--to", "person:"+person.Str("handle"), "--role", "Primary", "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Death", "--date", "1800-01-01", "--to", "person:"+person.Str("handle"), "--role", "Primary", "--primary", "death")
	result := s.command(t, "", "tree", "verify", "--severity", "error")
	data, _ := resource.Encode(result)
	if result["complete"] != true || !strings.Contains(string(data), person.Str("handle")) || !strings.Contains(string(data), `"rule_id":5`) {
		t.Fatal("native genealogy findings missing", result)
	}
	file := filepath.Join(t.TempDir(), "image.png")
	writeOCRFixture(t, file)
	media := s.written(t, "", "media", "upload", file, "--to", "person:"+person.Str("handle"))
	s.command(t, "", "media", "faces", "tag", media.Str("handle"), "--person", person.Str("handle"), "--region", "10,20,30,40")
	current := s.stored(t, resource.Media, media.Str("handle"))
	missing, _ := resource.Clone(current)
	missing["path"] = "missing-image.png"
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{{Type: resource.Media, Before: current, After: missing}}); err != nil {
		t.Fatal(err)
	}
	result = s.command(t, "", "media", "missing")
	data, _ = resource.Encode(result)
	if result["complete"] != true || result.Str("count") != "1" || !strings.Contains(string(data), "missing-image.png") || !strings.Contains(string(data), "media_references") || !strings.Contains(string(data), "[10,20,30,40]") {
		t.Fatal("native missing-media owner context missing", result)
	}
}
