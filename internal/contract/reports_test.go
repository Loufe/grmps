package contract_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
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

// TestNativeMisleadingRefusals documents refusals the pinned server sends
// without naming their cause: a bare 422 for a report option of, a bare 404
// for negative tile coordinates, which no route matches, and a bare 404 for
// an inline filter rule its namespace lacks. The CLI refuses the first two
// first and explains the third. A failure means upstream changed the
// refusal; review endpoint.ValidateReportOptions, the media tile flags,
// --filter-rules reads and the misleading-refusals server gap.
func TestNativeMisleadingRefusals(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	file := filepath.Join(t.TempDir(), "synthetic-map.png")
	writeOCRFixture(t, file)
	media := s.written(t, "", "media", "upload", file)
	for _, tc := range []struct {
		name    string
		request gramps.Request
		status  int
	}{
		{"report option of", gramps.Request{Method: "POST", Path: "reports/indiv_complete/file", Query: url.Values{"options": {`{"of":"synthetic.html"}`}}}, http.StatusUnprocessableEntity},
		{"negative tile", gramps.Request{Method: "GET", Path: "media/" + media.Str("handle") + "/tile/0/-1/0"}, http.StatusNotFound},
		{"missing filter rule", gramps.Request{Method: "GET", Path: "people/", Query: url.Values{"rules": {`{"rules":[{"name":"SyntheticMissingRule"}]}`}}}, http.StatusNotFound},
	} {
		// Each request only reads, so the read client sends it.
		_, err := s.client.Do(t.Context(), tc.request)
		var refused *gramps.APIError
		if !errors.As(err, &refused) || refused.StatusCode != tc.status || refused.Message != http.StatusText(tc.status) || len(refused.Fields) != 0 {
			t.Fatal("pinned API no longer sends this refusal without its cause", tc.name, err)
		}
	}
}
