package mcpserver

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCutWithoutLinesKeepsWholeCharacters(t *testing.T) {
	t.Parallel()
	text := "a" + strings.Repeat("é", maxText/2)
	kept, note, found := strings.Cut(cut(text), "\n[Output cut to ")
	if !found || len(kept) > maxText || !utf8.ValidString(kept) || !strings.HasPrefix(note, "49999 of 50001 bytes;") {
		t.Fatal("cut", len(kept), note)
	}
}
