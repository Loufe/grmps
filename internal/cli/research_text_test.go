package cli

import (
	"strings"
	"testing"
)

func assertViewText(t *testing.T, base, args, fragments []string) string {
	t.Helper()
	text := commandText(t, base, args, fragments...)
	for _, native := range []string{"9007199254740993", "_handle", "\"handle\"", "_list", "section_status", "date_native"} {
		if strings.Contains(text, native) {
			t.Errorf("native field or value %q in %s output:\n%s", native, strings.Join(args, " "), text)
		}
	}
	return text
}
