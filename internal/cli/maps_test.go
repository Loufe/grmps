package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestMapBoundsEditsPreserveSelectedEvidenceAndRejectStaleReviews(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1","attribute_list":[{"type":"Other","value":"keep"},{"type":"map:bounds","value":"[[2,1],[1,2]]","private":true,"citation_list":["c1"],"future":9223372036854775807},{"type":"map:bounds","value":"[[3,4],[5,6]]"}],"future":{"untouched":true}}`)
	start := len(server.Requests())
	_, _, err := execute(t, "", append(base, "maps", "media", "edit", "O1", "--bounds", `[[1,2],[3,4]]`)...)
	if err == nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatal("ambiguous bounds were changed", err)
	}
	out, _, err := execute(t, "", append(base, "maps", "media", "edit", "O1", "--bounds", `[[1,2],[3,4]]`, "--attribute-index", "1", "--result", "record")...)
	if err != nil || !strings.Contains(out, `9223372036854775807`) || !strings.Contains(out, `"private":true`) || !strings.Contains(out, `"citation_list":["c1"]`) {
		t.Fatal("bounds edit lost metadata", out, err)
	}
	var record resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &record))
	attrs := resource.List(record["attribute_list"])
	if len(attrs) != 3 || attrs[0].Str("value") != "keep" || attrs[2].Str("value") != "[[3,4],[5,6]]" {
		t.Fatal("bounds edit reordered or changed other attributes", record)
	}
	out, _, err = execute(t, "", append(base, "maps", "media", "edit", "O1", "--bounds", `[[2,3],[4,5]]`, "--attribute-index", "1", "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var preview resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &preview))
	server.SeedJSON(t, "media", `{"handle":"m1","gramps_id":"O1","attribute_list":[{"type":"map:bounds","value":"[[0,0],[1,1]]"}]}`)
	start = len(server.Requests())
	_, _, err = execute(t, "", append(base, "maps", "media", "edit", "O1", "--bounds", `[[2,3],[4,5]]`, "--attribute-index", "0", "--expect", preview.Str("review_hash"))...)
	if err == nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatal("stale map review wrote", err)
	}
}

func TestPlaceCoordinatesFromAnExplicitCGNDBFeatureAreCited(t *testing.T) {
	t.Parallel()
	gazetteerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/geonames/ABCDE.json" {
			http.NotFound(w, r)
			return
		}
		testcheck.Check(t).Result(fmt.Fprint(w, `{"id":"ABCDE","name":"Example Falls","status":{"code":"official"},"concise":{"code":"TOWN"},"province":{"code":"35"},"location":"Example County","latitude":45.1234567890123456789,"longitude":-80.5}`))
	}))
	defer gazetteerServer.Close()
	server, base := recordServer(t)
	setCGNDB(t, gazetteerServer.URL)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1"}`)
	server.SeedJSON(t, "places", `{"handle":"p1","gramps_id":"P1","title":"Example Falls","lat":"","long":"","urls":[{"path":"https://example.org/kept","type":"Web Home"}],"citation_list":[]}`)
	start := len(server.Requests())
	for _, args := range [][]string{{"--cgndb", "ABCDE"}, {"--cgndb", "ABCDE", "--citation", "C1", "--latitude", "1"}, {"--clear", "--citation", "C1"}} {
		if _, _, err := execute(t, "", append(append(base, "maps", "places", "edit", "P1"), args...)...); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if len(mutations(server.Requests()[start:])) != 0 {
		t.Fatal("rejected gazetteer edit wrote")
	}
	args := append(slices.Clone(base), "maps", "places", "edit", "P1", "--cgndb", "ABCDE", "--citation", "C1", "--result", "record")
	out, _, err := execute(t, "", args...)
	if err != nil {
		t.Fatal(err)
	}
	var record resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &record))
	urls := resource.List(record["urls"])
	if record.Str("lat") != "45.1234567890123456789" || record.Str("long") != "-80.5" || record.Str("title") != "Example Falls" || len(urls) != 2 || urls[0].Str("path") != "https://example.org/kept" ||
		urls[1].Str("path") != gazetteerServer.URL+"/geonames/ABCDE.html" || urls[1].Str("desc") != "CGNDB ABCDE: Example Falls (TOWN, Example County, ON; official)" || !strings.Contains(out, `"citation_list":["c1"]`) {
		t.Fatal("gazetteer place edit", out)
	}
	start = len(server.Requests())
	if _, _, err := execute(t, "", args...); err != nil || len(mutations(server.Requests()[start:])) != 0 {
		t.Fatal("repeated gazetteer edit was not a no-op", err)
	}
}
