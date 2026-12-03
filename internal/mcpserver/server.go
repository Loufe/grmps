// Package mcpserver serves grmps over the Model Context Protocol through the
// caller's command runner and optional browser setup handler.
package mcpserver

import (
	"context"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Output is what one command run printed and its exit code.
type Output struct {
	Stdout, Stderr Capture
	Exit           int
	write          bool
	// logged is set when the server log keeps the output.
	logged bool
}

// Invocation gives the runner command arguments and the tool's review controls.
// The runner applies those controls after parsing the command.
type Invocation struct {
	Class   Class
	Args    []string
	Input   string
	Preview bool
	Expect  string
}

// Runner runs a command and stops it when ctx is done.
type Runner func(ctx context.Context, invocation Invocation) Output

// Options configure a server.
type Options struct {
	Version string
	// Instructions orient the assistant when it connects; gramps_help without
	// words follows them with the reachable commands.
	Instructions string
	Run          Runner
	// ShowEvidence lists the record types whose show command takes --evidence.
	ShowEvidence []string
	// Setup opens a local setup page and returns its URL when enabled.
	Setup func() (string, error)
	// Log is the server log, which keeps what a result may not deliver: a
	// write's report when its call is stopped or its output cut, and a panic.
	Log io.Writer
}

// callFlags come first in every call, so a later flag from the assistant
// overrides the lock wait and the deadline. JSON errors carry a write's
// outcome and recovery steps.
var callFlags = []string{"--error-format=json", "--lock-timeout=10s", "--deadline=2m"}

// Serve answers requests on in and out until in ends or ctx is done.
func Serve(ctx context.Context, in io.Reader, out io.Writer, options Options) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "grmps", Version: options.Version}, &mcp.ServerOptions{Instructions: options.Instructions})
	calls := &dispatcher{Options: options}
	for _, t := range tools {
		definition := &mcp.Tool{Name: t.name, Description: t.description, InputSchema: schema(t.params), Annotations: annotations(t.class)}
		mcp.AddTool(server, definition, calls.handler(t))
	}
	if options.Setup != nil {
		setup := &mcp.Tool{
			Name:        "gramps_setup",
			Description: "Open browser setup for Gramps Web sign-in and optional access to a folder for files.",
			InputSchema: schema(nil),
		}
		mcp.AddTool(server, setup, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			url, err := options.Setup()
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Open this setup link in your browser.\n" + url}}}, nil, nil
		})
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: writeCloser{out}})
}

// dispatcher runs tool calls, which the SDK runs concurrently, and writes to
// the server log what their results may not deliver.
type dispatcher struct {
	Options
	logMu sync.Mutex
}

// handler runs one tool call. A panic ends only its own call, since ending
// the server would also stop every call in flight, writes included.
func (d *dispatcher) handler(t tool) mcp.ToolHandlerFor[arguments, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, a arguments) (result *mcp.CallToolResult, _ any, _ error) {
		invocation := Invocation{
			Class: t.class, Preview: a.DryRun || t.class == Reviewed && a.Expect == "",
			Expect: a.Expect,
		}
		defer func() {
			if p := recover(); p != nil {
				message := "grmps stopped on an internal error."
				if d.log(fmt.Sprintf("grmps mcp: %s panicked: %v\n%s", invocation.logLabel(t.name), p, debug.Stack())) {
					message += " See the grmps server log for details."
				}
				if t.class != Read {
					message += " Any write it began is uncertain: inspect the records it names and history list before repeating it."
				}
				result = failure(message)
			}
		}()
		run := func(args []string, input string) Output {
			invocation.Args, invocation.Input = slices.Concat(callFlags, args), input
			out := d.Run(ctx, invocation)
			out.write = t.class != Read
			if out.write {
				out.logged = d.keep(ctx, t.name, invocation, out)
			}
			return out
		}
		return t.handle(call{run: run, instructions: d.Instructions, showEvidence: d.ShowEvidence}, a), nil, nil
	}
}

// keep writes a write call's report to the server log when the assistant may
// not receive it whole: the client stopped the call, or disconnected, or the
// output is longer than a result returns.
func (d *dispatcher) keep(ctx context.Context, tool string, invocation Invocation, out Output) bool {
	reason := "printed more than the assistant receives"
	switch {
	case ctx.Err() != nil:
		reason = "was stopped by the client"
	case out.Stdout.size+out.Stderr.size <= maxText:
		return false
	}
	entry := fmt.Sprintf("grmps mcp: %s %s; exit status %d:\n", invocation.logLabel(tool), reason, out.Exit)
	for _, stream := range []Capture{out.Stdout, out.Stderr} {
		if text := stream.String(); text != "" {
			entry += strings.TrimSuffix(text, "\n") + "\n"
		}
	}
	return d.log(entry)
}

func (i Invocation) logLabel(tool string) string {
	label := fmt.Sprintf("%s %q", tool, i.Args)
	if i.Preview {
		return label + " (preview)"
	}
	if i.Expect != "" {
		return label + " (approval supplied)"
	}
	return label
}

func (d *dispatcher) log(entry string) bool {
	if d.Log == nil {
		return false
	}
	d.logMu.Lock()
	defer d.logMu.Unlock()
	n, err := io.WriteString(d.Log, entry)
	return err == nil && n == len(entry)
}

// writeCloser leaves the stream open; its owner closes it.
type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }
