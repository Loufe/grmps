package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/media"
)

func TestMediaUploadVerifiedMetadataAndResume(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","source_handle":"s1"}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","media_list":[],"future":9007199254740993}`)
	file := filepath.Join(t.TempDir(), "scan.jpg")
	if err := os.WriteFile(file, []byte{0xff, 0xd8, 0xff, 0xe0, 0, 1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	args := append(slices.Clone(base), "media", "upload", file, "--title", "Baptism register", "--original-url", "https://example.org/register/12", "--citation", "C1", "--to", "person:I1")
	out, _, err := execute(t, "", append(args, "--dry-run")...)
	if err != nil || len(mutations(server.Requests())) != 0 || !strings.Contains(out, "SHA256") && !strings.Contains(out, "sha256") {
		t.Fatalf("preview: %s %v", out, err)
	}
	out, notices, err := execute(t, "", append(args, "--progress", "--result", "diff")...)
	if err != nil || !strings.Contains(out, `"verified":true`) || !strings.Contains(out, `"outcome":"created"`) || !strings.Contains(out, "Baptism register") || !strings.Contains(notices, "Media: workflow complete") {
		t.Fatalf("upload: %s %v", out, err)
	}
	records := server.Records(resource.Media)
	if len(records) != 1 {
		t.Fatal(records)
	}
	record := records[0]
	assertMediaUploadEffects(t, out, record)
	if record.Str("mime") != "image/jpeg" || resource.OriginalURLs(record)[0] != "https://example.org/register/12" || len(record["citation_list"].([]any)) != 1 {
		t.Fatal(record)
	}
	if person := server.Record(resource.People, "p1"); resource.List(person["media_list"])[0].Str("ref") != record.Str("handle") || person.Str("future") != "9007199254740993" {
		t.Fatal(person)
	}
	start := len(server.Requests())
	out, _, err = execute(t, "", append(args, "--resume", record.Str("handle"))...)
	if err != nil || len(mutations(server.Requests()[start:])) != 0 || !strings.Contains(out, `"outcome":"unchanged"`) {
		t.Fatalf("resume wrote: %s %v", out, err)
	}
	if _, _, err = execute(t, "", append(base, "media", "verify", record.Str("handle"), file)...); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, []byte("wrong file"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = execute(t, "", append(base, "media", "verify", record.Str("handle"), file)...); err == nil {
		t.Fatal("wrong file verified")
	}
	if _, err := media.Upload(context.Background(), write.NewRuntime(server.Writer(), ""), media.UploadOptions{File: file, OriginalURL: "file:///secret"}); err == nil {
		t.Fatal("invalid URL accepted")
	}
}

func assertMediaUploadEffects(t *testing.T, out string, record resource.Object) {
	t.Helper()
	var result resource.Object
	if err := jsoninput.Decode([]byte(out), &result); err != nil {
		t.Fatal(err)
	}
	affected, diffs := resource.List(result["affected"]), resource.List(result["diff"])
	if result["diff_complete"] != true || len(affected) != 2 || len(diffs) != 2 {
		t.Fatalf("upload lost or duplicated known effects: %s", out)
	}
	mediaReceipts, mediaDiffs := 0, 0
	for _, effect := range affected {
		if effect.Str("handle") == record.Str("handle") {
			mediaReceipts++
			if effect.Str("outcome") != "created" || effect.Str("gramps_id") != record.Str("gramps_id") || effect["verified"] != true {
				t.Fatalf("new upload reported only its later metadata update: %s", out)
			}
		}
	}
	for _, diff := range diffs {
		if diff.Str("handle") == record.Str("handle") {
			mediaDiffs++
			if diff.Str("action") != "created" {
				t.Fatalf("upload creation missing from complete diff: %s", out)
			}
		}
	}
	if mediaReceipts != 1 || mediaDiffs != 1 {
		t.Fatalf("upload creation omitted or duplicated: %s", out)
	}
}
