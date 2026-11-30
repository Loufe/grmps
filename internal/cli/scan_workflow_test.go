package cli

import (
	"os"
	"path/filepath"

	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestScanToFactEvidenceWorkflow(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Maria","surname_list":[{"surname":"Sample"}]},"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1,"media_list":[],"citation_list":[],"note_list":[]}`)
	commands := [][]string{
		{"sources", "create", "--set", "title=Parish baptism register", "--set", "pubinfo=Sampletown, 1880–1885"},
	}
	for _, args := range commands {
		if _, _, err := execute(t, "", append(base, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	source := server.Records(resource.Sources)[0]
	out, _, err := execute(t, "", append(base, "citations", "create", "--source", source.Str("handle"), "--set", "page=Volume 2, folio 12", "--original-url", "https://example.org/register/12")...)
	if err != nil {
		t.Fatalf("citation: %s %v", out, err)
	}
	citation := server.Records(resource.Citations)[0]
	out, _, err = execute(t, "", append(base, "events", "create", "--type", "Baptism", "--set", "note_list=[]", "--date", "1883-02-05", "--to", "person:I1", "--add", "citation_list="+citation.Str("handle"))...)
	if err != nil {
		t.Fatalf("event: %s %v", out, err)
	}
	event := server.Records(resource.Events)[0]
	scan := filepath.Join(t.TempDir(), "baptism.jpg")
	if err := os.WriteFile(scan, []byte{0xff, 0xd8, 0xff, 0xe0, 42, 43, 44}, 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err = execute(t, "", append(base, "media", "upload", scan, "--title", "Baptism, folio 12", "--original-url", "https://example.org/register/12", "--citation", citation.Str("handle"), "--to", "citation:"+citation.Str("handle"), "--to", "event:"+event.Str("handle"))...)
	if err != nil {
		t.Fatalf("scan: %s %v", out, err)
	}
	media := server.Records(resource.Media)[0]
	for _, record := range []resource.Object{server.Record(resource.Citations, citation.Str("handle")), server.Record(resource.Events, event.Str("handle"))} {
		if resource.List(record["media_list"])[0].Str("ref") != media.Str("handle") {
			t.Fatal(record)
		}
	}
	if server.Record(resource.People, "p1").Str("birth_ref_index") != "-1" {
		t.Fatal("baptism silently selected as birth")
	}
	if _, _, err = execute(t, "", append(base, "notes", "create", "--text", "Read the marginal annotation; date is baptism, not birth.", "--to", "event:"+event.Str("handle"))...); err != nil {
		t.Fatal(err)
	}
	if len(server.Record(resource.Events, event.Str("handle"))["note_list"].([]any)) != 1 {
		t.Fatal("interpretation missing")
	}
}
