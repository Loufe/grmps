package cli

import (
	"strings"
	"testing"
)

func TestSchemaDiscoveryIsOffline(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	out, _, err := execute(t, "", "--url", "http://127.0.0.1:1", "schema", "people", "--path", "gender")
	if err != nil || !strings.Contains(out, `"readable_values"`) || !strings.Contains(out, `"male":1`) {
		t.Fatal("offline schema missing accepted values", out, err)
	}
	out, _, err = execute(t, "", "schema", "families", "--path", "child_ref_list[]", "--depth", "2")
	if err != nil || !strings.Contains(out, `"writable":false`) || !strings.Contains(out, "families add-child") {
		t.Fatal("schema lacks dedicated workflow", out, err)
	}
	for _, args := range [][]string{{"schema", "unknown"}, {"schema", "people", "--path", "nope"}, {"schema", "people", "--depth", "9"}} {
		if _, _, err := execute(t, "", args...); err == nil {
			t.Fatal("invalid schema discovery accepted", args)
		}
	}
}
