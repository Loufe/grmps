package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/atomicfile"
	"github.com/Loufe/grmps/internal/connect"
	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
	"github.com/spf13/cobra"
)

type apiOptions struct {
	method, path                    string
	query                           []string
	data, file, contentType, output string
	noAuth, dryRun, records         bool
	// values and body are prepared from the flags before previewing or sending.
	values url.Values
	body   []byte
}

const apiHelp = "PATH is relative to /api/. Send JSON with --data or a file with --file; --output saves the response unchanged and --dry-run previews the request without sending it. Nothing is redacted, so pass credentials with --data @FILE or @- and keep output private. A PUT replaces the whole record, so its body is first checked for missing fields. Refused: POST transactions/, bulk edits, bulk deletion and the server jobs that import, restore, import media archives, undo, repair or migrate; use sync, TYPE edit or delete, import file, tree restore, media import-archive, history undo, tree repair or migrate. Its writes are unverified."

const apiExample = "  grmps api GET metadata/\n  grmps api GET people/ -q page=1 -q pagesize=10\n  grmps api POST people/query/ --data '{\"select\":[\"handle\",\"gramps_id\"],\"limit\":10}'\n  grmps api GET openapi.json --no-auth\n  grmps api PUT people/HANDLE --data @person.json --dry-run"

func (a *app) apiCommand() *cobra.Command {
	var options apiOptions
	cmd := &cobra.Command{
		Annotations:       map[string]string{"write": "true"},
		ValidArgsFunction: completeArg(0, completeEnum(gramps.Methods, false)),
		Use:               "api METHOD PATH",
		Short:             "Call an API endpoint using the current session",
		Long:              apiHelp,
		Args:              cobra.ExactArgs(2),
		Example:           apiExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			options.method, options.path, options.records = args[0], args[1], a.raw
			mutates := !gramps.ReadOperation(options.method, options.path)
			var err error
			options.values, err = queryValues(options.query)
			if err != nil {
				return err
			}
			hasBody := cmd.Flags().Changed("data") || cmd.Flags().Changed("file")
			if hasBody && (strings.EqualFold(options.method, "GET") || strings.EqualFold(options.method, "HEAD")) {
				return fault.InvalidInput(errors.New("GET and HEAD requests cannot use --data or --file"))
			}
			if cmd.Flags().Changed("content-type") && !cmd.Flags().Changed("file") {
				return fault.InvalidInput(errors.New("--content-type requires --file"))
			}
			if cmd.Flags().Changed("file") {
				if _, _, err := mime.ParseMediaType(options.contentType); err != nil {
					return fault.InvalidInput(fmt.Errorf("invalid --content-type: %w", err))
				}
				options.body, err = fileinput.Read(cmd.Context(), options.file, fileinput.MaxBufferedInputBytes)
				if err != nil {
					return fmt.Errorf("read request file: %w", err)
				}
			}
			if cmd.Flags().Changed("data") {
				if options.body, err = readInput(cmd, options.data); err != nil {
					return fmt.Errorf("read request body: %w", err)
				}
				if jsoninput.Validate(options.body) != nil {
					return fault.InvalidInput(errors.New("request body must be valid JSON"))
				}
			}
			if _, _, err := resource.Replacement(options.method, options.path, options.body); err != nil {
				return err
			}
			connection := a.connection(a.timeout)
			connection.Anonymous = options.noAuth || options.dryRun
			var client *gramps.Client
			var runtime write.Runtime
			if mutates && !options.dryRun {
				runtime, err = a.runtime(cmd, connection)
				client = runtime.Client()
			} else {
				client, err = connect.Client(cmd.Context(), connection)
			}
			if err != nil {
				return err
			}
			if err := refuseRawOperation(client, options); err != nil {
				return err
			}
			if options.dryRun {
				preview, err := apiPreview(client, options)
				if err != nil {
					return err
				}
				return a.outputValue(cmd, preview)
			}
			var session *write.Session
			if mutates {
				session, err = runtime.Acquire(cmd.Context())
				if err != nil {
					return err
				}
				defer session.Close()
			}
			result, err := runAPI(cmd.Context(), client, session, options)
			if err != nil {
				return err
			}
			switch {
			case result.receipt != nil && result.exact:
				return a.outputReceipt(cmd, output.RawData(result.body), &result.receipt.Outcome)
			case result.receipt != nil:
				return a.outputWrite(cmd, *result.receipt)
			case result.exact:
				return a.outputValue(cmd, output.RawData(result.body))
			}
			return a.outputValue(cmd, result.value)
		},
	}
	cmd.Flags().StringArrayVarP(&options.query, "query", "q", nil, "API query parameter KEY=VALUE (repeatable)")
	inputFlag(cmd, &options.data, "data", "JSON body, @FILE, or @- to read stdin")
	fileFlag(cmd, &options.file, "file", "Send unchanged bytes from this regular file")
	cmd.Flags().StringVar(&options.contentType, "content-type", "application/octet-stream", "MIME type for --file")
	savedFileFlag(cmd, &options.output, "output", "Save exact response bytes to a new file; refuse overwrites")
	cmd.MarkFlagsMutuallyExclusive("data", "file")
	cmd.Flags().BoolVar(&options.noAuth, "no-auth", false, "Send no credentials (for public endpoints)")
	attachReviewFlags(cmd, previewOnly, &options.dryRun, nil, "Show the method, URL and body without sending anything")
	return cmd
}

// apiResult is a JSON value, the exact response bytes, or a mutation receipt.
// A receipt with exact bytes returns the original response for --result record.
type apiResult struct {
	value   output.Text
	body    []byte
	exact   bool
	receipt *write.Result
}

// runAPI sends a prepared request. Mutating requests require the session
// holding the shared write lock; read-only requests pass a nil session.
func runAPI(ctx context.Context, client *gramps.Client, session *write.Session, options apiOptions) (apiResult, error) {
	request := gramps.Request{Method: options.method, Path: options.path, Query: options.values, Body: options.body, NoAuth: options.noAuth}
	if options.file != "" {
		request.ContentType = options.contentType
	}
	if session == nil {
		return readAPI(ctx, client, request, options.output)
	}
	if options.output != "" {
		var sent *native.RawResult
		err := atomicfile.Claim(options.output, func(w io.Writer) error {
			request.Into = w
			result, err := native.RawAPI(ctx, session, request)
			if err == nil {
				sent = &result
			}
			return err
		})
		if err != nil && sent != nil {
			return apiResult{}, &outputError{Err: err, Result: &sent.Outcome}
		}
		if err != nil {
			return apiResult{}, err
		}
		sent.Value = apiSaved{Output: options.output, Bytes: sent.Response.Size}
		return apiResult{receipt: &sent.Result}, nil
	}
	sent, err := native.RawAPI(ctx, session, request)
	if err != nil {
		return apiResult{}, err
	}
	switch {
	case options.records:
		return apiResult{body: sent.Response.Body, exact: true, receipt: &write.Result{Outcome: sent.Outcome, Diff: sent.Diff}}, nil
	case sent.Reported:
		return apiResult{receipt: &write.Result{Outcome: sent.Outcome, Diff: sent.Diff}}, nil
	}
	response := apiResponse{Response: json.RawMessage(sent.Response.Body)}
	if jsoninput.Validate(sent.Response.Body) != nil {
		response.Response = string(sent.Response.Body)
	}
	sent.Value = response
	return apiResult{receipt: &sent.Result}, nil
}

// apiSaved names the file a sent request's response was saved to.
type apiSaved struct {
	Output string `json:"output"`
	Bytes  int64  `json:"bytes"`
}

// apiResponse is a sent request's response: its JSON, or its text when it is not JSON.
type apiResponse struct {
	Response any `json:"response"`
}

// readAPI sends a read-only request, saving its exact response to a new
// output file when one is named. A POST reaches it only when
// gramps.ReadOperation admits it as a read.
func readAPI(ctx context.Context, client *gramps.Client, request gramps.Request, output string) (apiResult, error) {
	if output == "" {
		resp, err := client.Do(ctx, request)
		if err != nil {
			return apiResult{}, err
		}
		return apiResult{body: resp.Body, exact: true}, nil
	}
	var size int64
	err := atomicfile.Claim(output, func(w io.Writer) error {
		request.Into = w
		resp, err := client.Do(ctx, request)
		if err == nil {
			size = resp.Size
		}
		return err
	})
	if err != nil {
		return apiResult{}, err
	}
	return apiResult{value: apiSaved{Output: output, Bytes: size}}, nil
}

// refuseRawOperation rejects routes reserved for typed commands before a
// preview or the write lock.
func refuseRawOperation(client *gramps.Client, options apiOptions) error {
	target, err := client.URL(options.path, options.values)
	if err != nil {
		return err
	}
	return endpoint.RefuseRawOperation(options.method, target)
}

// apiRequestPreview describes a request without sending it: its method, URL and authentication, then the file or JSON body it would send and the output it would save to.
type apiRequestPreview struct {
	write.PreviewHead
	Method        string `json:"method"`
	URL           string `json:"url"`
	Authenticated bool   `json:"authenticated"`
	Validation    string `json:"validation"`
	*apiFile
	Body   json.RawMessage `json:"body,omitempty"`
	Output string          `json:"output,omitempty"`
}

// apiFile is a request's file body: its path, size and content type.
type apiFile struct {
	File        string `json:"file"`
	Bytes       int    `json:"bytes"`
	ContentType string `json:"content_type"`
}

// apiPreview describes the request without sending it.
func apiPreview(client *gramps.Client, options apiOptions) (*apiRequestPreview, error) {
	method := strings.ToUpper(options.method)
	if !slices.Contains(gramps.Methods, method) {
		return nil, fault.InvalidInput(fmt.Errorf("unsupported HTTP method %q", method))
	}
	target, err := client.URL(options.path, options.values)
	if err != nil {
		return nil, err
	}
	preview := &apiRequestPreview{PreviewHead: write.PreviewHead{DryRun: true}, Method: method, URL: target.String(), Authenticated: !options.noAuth, Validation: "request_only", Output: options.output}
	if options.file != "" {
		preview.apiFile = &apiFile{File: options.file, Bytes: len(options.body), ContentType: options.contentType}
	} else if options.body != nil {
		preview.Body = json.RawMessage(options.body)
	}
	return preview, nil
}

func (s apiSaved) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Fields(output.Field("Output", s.Output), output.Field("Bytes", s.Bytes))
	return p.Err()
}

func (s apiResponse) WriteText(w io.Writer) error {
	p := output.NewText(w)
	p.Line("Response:")
	switch body := s.Response.(type) {
	case string:
		p.Indent(func(p *output.Layout) { p.Block(body) })
	case json.RawMessage:
		p.Indent(func(p *output.Layout) { p.Block(string(body)) })
	}
	return p.Err()
}

func (s apiRequestPreview) WriteText(w io.Writer) error {
	p := output.NewText(w)
	s.RenderText(p)
	p.Line(s.Method, s.URL)
	p.Fields(output.Field("Authenticated", s.Authenticated), output.Field("Output", s.Output))
	if s.apiFile != nil {
		p.Fields(output.Field("File", s.File), output.Field("Bytes", s.Bytes), output.Field("Content type", s.ContentType))
	}
	if len(s.Body) > 0 {
		p.Line("Request body:")
		p.Indent(func(p *output.Layout) { p.Block(string(s.Body)) })
	}
	return p.Err()
}
