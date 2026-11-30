package contract_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeRelativeFamilyAndPlaceTimelineContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	father := s.written(t, "", "people", "create", "--given", "Father", "--gender", "male")
	child := s.written(t, "", "people", "create", "--given", "Child")
	family := s.written(t, "", "families", "create", "--father", father.Str("handle"), "--child", child.Str("handle"))
	root := s.written(t, "", "places", "create", "--title", "County")
	place := s.written(t, "", "places", "create", "--title", "Town", "--link-add", `placeref_list={"ref":"`+root.Str("handle")+`"}`)
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1850", "--place", place.Str("handle"), "--to", "person:"+father.Str("handle"), "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1880", "--place", place.Str("handle"), "--to", "person:"+child.Str("handle"), "--primary", "birth")
	s.command(t, "", "events", "create", "--type", "Occupation", "--date", "1890", "--place", place.Str("handle"), "--to", "person:"+father.Str("handle"))
	s.command(t, "", "events", "create", "--type", "Naturalization", "--date", "1900", "--place", place.Str("handle"), "--to", "person:"+child.Str("handle"))
	result := s.command(t, "", "people", "relative-timeline", child.Str("handle"), "--first=false", "--last=false", "--relatives", "father", "--relative-event-classes", "vocational", "--event-classes", "travel", "--locale", "en", "--native-dates")
	counts := map[string]int{}
	for _, event := range resource.List(result["records"]) {
		counts[event.Str("type")]++
		if event.Obj("date_native") == nil {
			t.Fatal("native date lost", event)
		}
	}
	if result["complete"] != true || counts["Occupation"] != 1 || counts["Naturalization"] != 1 || counts["Birth"] != 0 {
		t.Fatal("native relative/category scope changed", result)
	}
	result = s.command(t, "", "families", "timeline", family.Str("handle"), "--event-classes", "vocational,travel")
	if result.Str("count") != "2" || result["complete"] != true {
		t.Fatal("native family category union dropped events", result)
	}
	result = s.command(t, "", "places", "timeline", root.Str("handle"), "--descendants", "--event-classes", "travel", "--dates", "1899/1/1-1901/12/31", "--evidence", "none")
	if result.Str("count") != "1" || resource.List(result["records"])[0].Str("type") != "Naturalization" || result["scope_complete"] != true {
		t.Fatal("native place backlinks/date/category scope changed", result)
	}
}
