package cli

import (
	"strings"
	"testing"
)

// assertViewText is commandText for a view that translates records instead of
// rendering them generically, which must also name no native handle or item
// list field and print no fixture's out-of-range change counter.
func assertViewText(t *testing.T, base, args, fragments []string) string {
	t.Helper()
	text := commandText(t, base, args, fragments...)
	for _, native := range []string{"9007199254740993", "_handle", "_list"} {
		if strings.Contains(text, native) {
			t.Errorf("%v: native field or value %q in\n%s", args, native, text)
		}
	}
	return text
}
