package mcpserver

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestPanicEndsOnlyItsCall injects a runner that panics, which no command
// does on purpose: the call fails, the server log keeps the panic with its
// command line and stack, and the server answers the next call.
func TestPanicEndsOnlyItsCall(t *testing.T) {
	t.Parallel()
	run := func(_ context.Context, _ Class, args []string, _ string) (out Output) {
		if slices.Contains(args, "panic") {
			panic("synthetic failure")
		}
		_, _ = out.Stdout.Write([]byte("ran"))
		return out
	}
	var log bytes.Buffer
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), serverIn, serverOut, Options{Run: run, Log: &log})
		_ = serverOut.Close()
	}()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(), &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := func(name string, args ...string) (string, bool) {
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"args": args}})
		if err != nil {
			t.Fatal(name, err)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
	if message, failed := text("gramps_write", "panic"); !failed || !strings.Contains(message, "internal error") || !strings.Contains(message, "Any write it began is uncertain") {
		t.Fatal("panicked call", failed, message)
	}
	if message, failed := text("gramps_read", "status"); failed || message != "ran" {
		t.Fatal("call after the panic", failed, message)
	}
	_ = session.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), `gramps_write ["--error-format=json" "--lock-timeout=10s" "--deadline=2m" "panic"] panicked: synthetic failure`) || !strings.Contains(log.String(), "runtime/debug.Stack") {
		t.Fatal("panic missing from the server log", log.String())
	}
}
