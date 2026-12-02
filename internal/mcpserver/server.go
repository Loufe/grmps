// Package mcpserver serves grmps over the Model Context Protocol through the
// caller's command runner and optional browser setup handler.
package mcpserver

import (
	"context"
	"io"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Output is what one command run printed and its exit code.
type Output struct {
	Stdout, Stderr []byte
	Exit           int
}

// Runner runs one command line, without the program name, with input as its
// standard input. It stops the command when ctx is done.
type Runner func(ctx context.Context, class Class, args []string, input string) Output

// Options configure a server.
type Options struct {
	Version string
	// Instructions orient the assistant when it connects; gramps_help without
	// words follows them with the reachable commands.
	Instructions string
	Run          Runner
	// ShowEvidence lists the record types whose show command takes --evidence.
	ShowEvidence []string
	// Setup opens a local sign-in page and returns its URL when enabled.
	Setup func() (string, error)
}

// callFlags come first in every call, so a later flag from the assistant
// overrides the lock wait and the deadline. JSON errors carry a write's
// outcome and recovery steps.
var callFlags = []string{"--error-format=json", "--lock-timeout=10s", "--deadline=2m"}

// Serve answers requests on in and out until in ends or ctx is done.
func Serve(ctx context.Context, in io.Reader, out io.Writer, options Options) error {
	server := mcp.NewServer(&mcp.Implementation{Name: "grmps", Version: options.Version}, &mcp.ServerOptions{Instructions: options.Instructions})
	for _, t := range tools {
		definition := &mcp.Tool{Name: t.name, Description: t.description, InputSchema: schema(t.params), Annotations: annotations(t.class)}
		mcp.AddTool(server, definition, func(ctx context.Context, _ *mcp.CallToolRequest, a arguments) (*mcp.CallToolResult, any, error) {
			run := func(args []string, input string) Output {
				return options.Run(ctx, t.class, slices.Concat(callFlags, args), input)
			}
			return t.handle(call{run: run, instructions: options.Instructions, showEvidence: options.ShowEvidence}, a), nil, nil
		})
	}
	if options.Setup != nil {
		setup := &mcp.Tool{
			Name:        "gramps_setup",
			Description: "Open a local browser sign-in link for the configured Gramps Web account.",
			InputSchema: schema(nil),
		}
		mcp.AddTool(server, setup, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			url, err := options.Setup()
			if err != nil {
				return nil, nil, err
			}
			return textResult(Output{Stdout: []byte("Open this sign-in link in your browser.\n" + url)}), nil, nil
		})
	}
	return server.Run(ctx, &mcp.IOTransport{Reader: io.NopCloser(in), Writer: writeCloser{out}})
}

// writeCloser leaves the stream open; its owner closes it.
type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }
