package resource

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

func TestCitationSummaryIncludesEveryOriginalURL(t *testing.T) {
	var record Object
	if err := jsoninput.Decode([]byte(`{"handle":"c1","page":"Page 12","confidence":3,"attribute_list":[{"type":"Original URL","value":"https://example.org/a"},{"type":"Original URL","value":"https://example.org/b"},{"type":"Original URL","value":"https://example.org/a"}],"profile":{"source":{"title":"Register"}}}`), &record); err != nil {
		t.Fatal(err)
	}
	summary := Citations.Summary().Of(record)
	if !reflect.DeepEqual(summary["original_urls"], []string{"https://example.org/a", "https://example.org/b"}) || summary.Str("page") != "Page 12" || summary.Str("source") != "Register" || summary.Str("confidence") != "high" {
		t.Fatalf("citation summary hid evidence: %v", summary)
	}
}
