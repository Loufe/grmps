package contract_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestReportContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Native report fixture")
	list := s.run(t, "", "report", "list")
	var profiles []resource.Object
	if err := jsoninput.Decode(list, &profiles); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, profile := range profiles {
		if profile.Str("id") == "indiv_complete" {
			id = profile.Str("id")
		}
	}
	if id == "" {
		t.Fatal("native individual report missing", string(list))
	}
	profile := s.command(t, "", "report", "options", id)
	if profile.Obj("options_help") == nil {
		t.Fatal("missing native option help", profile)
	}
	output := filepath.Join(t.TempDir(), "summary.html")
	result := s.command(t, "", "report", "generate", id, "--option", "pid="+person.Str("gramps_id"), "--option", "off=html", "--output", output)
	data, err := os.ReadFile(output)
	if err != nil || result["downloaded"] != true || !bytes.Contains(data, []byte("Native report fixture")) {
		t.Fatal("native report not downloaded correctly", result, err, string(data))
	}
	status := s.command(t, "", "server-job", "get", result.Str("job_id"))
	if status.Str("state") != "SUCCESS" {
		t.Fatal(status)
	}
}
