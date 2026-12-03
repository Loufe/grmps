package mcpserver

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestPanicEndsOnlyItsCall injects a runner that panics, which no command
// does on purpose: the call fails, the server log keeps the panic with its
// command line and stack, and the server answers the next call.
func TestPanicEndsOnlyItsCall(t *testing.T) {
	t.Parallel()
	run := func(_ context.Context, invocation Invocation) (out Output) {
		if slices.Contains(invocation.Args, "panic") {
			panic("synthetic failure")
		}
		_, _ = out.Stdout.Write([]byte("ran"))
		return out
	}
	var log bytes.Buffer
	session, stop := startTestMCP(t, Options{Run: run, Log: &log})
	if message, failed := testToolText(t, session, "gramps_reviewed_write", "panic"); !failed || !strings.Contains(message, "internal error") || !strings.Contains(message, "Any write it began is uncertain") {
		t.Fatal("panicked call", failed, message)
	}
	if message, failed := testToolText(t, session, "gramps_read", "status"); failed || message != "ran" {
		t.Fatal("call after the panic", failed, message)
	}
	stop()
	if !strings.Contains(log.String(), `gramps_reviewed_write ["--error-format=json" "--lock-timeout=10s" "--deadline=2m" "panic"] (preview) panicked: synthetic failure`) || !strings.Contains(log.String(), "runtime/debug.Stack") {
		t.Fatal("panic missing from the server log", log.String())
	}
}

func TestOversizedWriteDiagnosticsKeepRecoveryInTheLog(t *testing.T) {
	t.Parallel()
	const lastLine = "Last recovery detail"
	run := func(_ context.Context, _ Invocation) (out Output) {
		out.Exit = 1
		_, _ = io.WriteString(&out.Stdout, "Partial result\n")
		_, _ = io.WriteString(&out.Stderr, strings.Repeat("Inspect the affected record.\n", 2500)+lastLine)
		return out
	}
	for _, name := range []string{"with server log", "without server log"} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			options := Options{Run: run}
			if name == "with server log" {
				options.Log = &log
			}
			session, stop := startTestMCP(t, options)
			reply, failed := testToolText(t, session, "gramps_write", "synthetic-failure")
			stop()
			if !failed || !strings.Contains(reply, "Diagnostic output cut to") || len(reply) > maxText+500 ||
				strings.Contains(reply, lastLine) || !strings.Contains(reply, "history list before repeating a write") {
				t.Fatal("write reply did not bound diagnostics and give recovery advice", len(reply), failed)
			}
			claimsLog := strings.Contains(reply, "the user can read the first")
			if claimsLog != (options.Log != nil) || claimsLog && !strings.Contains(log.String(), lastLine) {
				t.Fatal("reply misstated whether the diagnostics reached the server log", claimsLog, log.Len())
			}
		})
	}
}

func startTestMCP(t *testing.T, options Options) (*mcp.ClientSession, func()) {
	t.Helper()
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), serverIn, serverOut, options)
		_ = serverOut.Close()
	}()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(t.Context(), &mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		_ = clientOut.Close()
		_ = clientIn.Close()
		t.Fatal(err)
	}
	stop := sync.OnceFunc(func() {
		_ = session.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
	t.Cleanup(stop)
	return session, stop
}

func testToolText(t *testing.T, session *mcp.ClientSession, name string, args ...string) (string, bool) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{"args": args}})
	if err != nil {
		t.Fatal(name, err)
	}
	return result.Content[0].(*mcp.TextContent).Text, result.IsError
}
