package endpoint_test

import (
	"reflect"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestBrowserBookmarksSelectOneTreeInOrder(t *testing.T) {
	data := []byte(`{"tree-a":{"people":["second","first"],"events":[]},"tree-b":{"people":["other"]}}`)
	lists, err := endpoint.BrowserBookmarks(data, "tree-a")
	if err != nil || !reflect.DeepEqual(lists, map[string][]string{"people": {"second", "first"}, "events": {}}) {
		t.Fatal(lists, err)
	}
	for _, invalid := range []string{
		`{"tree-b":{"people":[]}}`,
		`{"tree-a":["first"]}`,
		`{"tree-a":{"person":["first"]}}`,
		`{"tree-a":{"tags":["first"]}}`,
		`{"tree-a":{"people":[1]}}`,
		`{"tree-a":{"people":["a/b"]}}`,
		`[]`,
	} {
		if _, err := endpoint.BrowserBookmarks([]byte(invalid), "tree-a"); err == nil {
			t.Fatal("accepted invalid browser bookmarks", invalid)
		}
	}
}

func TestBookmarkViewKeepsDanglingHandlesInPlace(t *testing.T) {
	fake := grampsfake.New(t)
	fake.Seed(t, "people", resource.Object{"handle": "first", "gramps_id": "I0001", "profile": map[string]any{"name_display": "Synthetic, Ada"}})
	view, dangling, err := endpoint.BookmarkView(t.Context(), fake.Client(), resource.People, []string{"gone", "first", "gone"})
	if err != nil || len(view) != 3 || !reflect.DeepEqual(dangling, []string{"gone"}) {
		t.Fatal(view, dangling, err)
	}
	if view[0].Summary["dangling"] != true || view[2].Summary["dangling"] != true || view[1].Summary["dangling"] != false || view[1].Summary.Str("gramps_id") != "I0001" || view[1].Summary.Str("name") != "Synthetic, Ada" {
		t.Fatal("bookmark view lost order or resolution", view)
	}
}
