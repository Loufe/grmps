package cli

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestReadableDatesAndConfidenceOnGenericCommands(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1"}`)
	out, _, err := execute(t, "", append(base, "citations", "create", "--input", `{"source_handle":"S1","page":"12","confidence":"high","date":"estimated about 1880"}`, "--result", "record")...)
	var citation resource.Object
	if decodeErr := jsoninput.Decode([]byte(out), &citation); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if err != nil || citation.Str("confidence") != "3" || citation.Str("source_handle") != "s1" || dates.DateText(citation.Obj("date")) != "estimated about 1880" {
		t.Fatalf("readable input lost confidence/date/source: %s, %v", out, err)
	}
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","date":{"modifier":0,"calendar":0,"quality":0,"newyear":0,"dateval":[0,0,1880,false],"text":"","sortval":2407715,"future":9007199254740993}}`)
	out, _, err = execute(t, "", append(base, "events", "edit", "E1", "--set", "date=between 1880 and 1882", "--result", "record", "--jq", ".date | {modifier,dateval,future}")...)
	if err != nil || !strings.Contains(out, `"modifier":4`) || !strings.Contains(out, `"dateval":[0,0,1880,false,0,0,1882,false]`) || !strings.Contains(out, `"future":9007199254740993`) {
		t.Fatalf("range input lost native precision or metadata: %s, %v", out, err)
	}
	summary := resource.Events.Summary().Of(server.Record(resource.Events, "e1"))
	if summary.Str("date") != "between 1880 and 1882" || summary.Str("type") != "Birth" {
		t.Fatalf("event summary lost readable date/type: %v", summary)
	}
	start := len(server.Requests())
	for _, input := range []string{"date=1900-02-29", "date=02/03/1880", `date={"modifier":4,"dateval":[0,0,1880,false]}`} {
		if _, _, err := execute(t, "", append(base, "events", "create", "--set", input)...); err == nil {
			t.Fatalf("invalid date accepted: %s", input)
		}
	}
	if len(server.Requests()) != start {
		t.Fatal("invalid date input contacted the server")
	}
}
