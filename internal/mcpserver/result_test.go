package mcpserver

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCutWithoutLinesKeepsWholeCharacters(t *testing.T) {
	t.Parallel()
	var out Output
	_, _ = out.Stdout.Write([]byte("a" + strings.Repeat("é", maxText/2)))
	kept, note, found := strings.Cut(out.Stdout.inline(maxText).render("Output", out), "\n[Output cut to ")
	if !found || len(kept) > maxText || !utf8.ValidString(kept) || !strings.HasPrefix(note, "49999 of 50001 bytes;") {
		t.Fatal("cut", len(kept), note)
	}
}

func TestFailedReplySharesBudgetBetweenOutputAndDiagnostics(t *testing.T) {
	t.Parallel()
	out := Output{Exit: 1}
	normal := strings.Repeat("normal output\n", 2900)
	diagnostic := "Recovery: inspect the affected record.\n" + strings.Repeat("erré\n", 5500)
	_, _ = out.Stdout.Write([]byte(normal))
	_, _ = out.Stderr.Write([]byte(diagnostic))
	result := textResult(out)
	text := result.Content[0].(*mcp.TextContent).Text
	if !result.IsError || !strings.Contains(text, diagnostic) || !strings.Contains(text, "exit status 1") {
		t.Fatal("failure reply lost its diagnostics or exit status")
	}
	if len(text) > maxText+300 || !strings.Contains(text, "[Output cut to ") || !utf8.ValidString(text) {
		t.Fatal("failed call exceeded the shared response budget", len(text))
	}
}
