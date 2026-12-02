// Package output formats command results and evaluates jq filters inside the CLI.
package output

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/itchyny/gojq"
)

type Options struct {
	Pretty                  bool
	JQRawOutput, ExitStatus bool
	Query                   string
	// Format is auto, json or text. Auto selects text only for a terminal
	// without JSON-specific options, so piped and saved output stays JSON.
	Format   string
	Terminal bool
	// TextStyle selects the presentation of records and caller-selected data.
	TextStyle TextStyle
}

type TextStyle uint8

const (
	NativeText TextStyle = iota
	// DataText keeps composite values as indented JSON and scalars as escaped text.
	DataText
)

type Formatter struct {
	options Options
	filter  *gojq.Code
}

// New compiles filters before a command makes requests or writes records.
func New(options Options) (*Formatter, error) {
	switch options.Format {
	case "", "auto":
		options.Format = "json"
		if options.Terminal && !options.Pretty && options.Query == "" && !options.JQRawOutput && !options.ExitStatus {
			options.Format = "text"
		}
	}
	if options.Format == "text" && options.Pretty {
		return nil, errors.New("--format text cannot combine with --pretty")
	}
	if (options.JQRawOutput || options.ExitStatus) && options.Query == "" {
		return nil, errors.New("--jq-raw-output and --jq-exit-status require --jq")
	}
	if (options.JQRawOutput || options.ExitStatus) && options.Format != "json" {
		return nil, errors.New("--jq-raw-output and --jq-exit-status require --format json")
	}
	if options.Query != "" {
		options.TextStyle = DataText
	}
	f := &Formatter{options: options}
	if options.Query != "" {
		query, err := gojq.Parse(options.Query)
		if err != nil {
			return nil, fmt.Errorf("invalid --jq filter: %w", err)
		}
		f.filter, err = gojq.Compile(query)
		if err != nil {
			return nil, fmt.Errorf("invalid --jq filter: %w", err)
		}
	}
	return f, nil
}

// UsesText reports whether an unprojected document's text view will be used.
func (f *Formatter) UsesText() bool {
	return f.options.Format == "text" && f.options.TextStyle == NativeText
}

// RawData is a native response whose text mode keeps the JSON data layout.
type RawData []byte

func (d RawData) WriteText(w io.Writer) error {
	selected := Formatter{options: Options{Format: "text", TextStyle: DataText}}
	return selected.writeData(context.Background(), w, d)
}

// WriteData prints a document in the data layout, the text view of a full
// document that --result record selects.
func WriteData(w io.Writer, value Text) error {
	data, err := JSON(value)
	if err != nil {
		return err
	}
	return RawData(data).WriteText(w)
}

// NativeData is an unchanged server response whose text mode uses the server renderer.
type NativeData []byte

func (d NativeData) WriteText(w io.Writer) error {
	selected := Formatter{options: Options{Format: "text"}}
	return selected.writeData(context.Background(), w, d)
}

// NativeDocument pairs an unchanged server response with the view of its endpoint.
type NativeDocument struct {
	Data []byte
	View Text
}

func (d NativeDocument) WriteText(w io.Writer) error { return d.View.WriteText(w) }

func (f *Formatter) Write(ctx context.Context, writer io.Writer, value Text) error {
	if value == nil {
		value = NativeData("null")
	}
	if f.UsesText() {
		return value.WriteText(writer)
	}
	data, err := JSON(value)
	if err != nil {
		return err
	}
	return f.writeData(ctx, writer, data)
}

// JSON returns a document's machine-readable representation, preserving native responses.
func JSON(value Text) ([]byte, error) {
	switch value := value.(type) {
	case NativeDocument:
		return value.Data, nil
	case RawData:
		return value, nil
	case NativeData:
		return value, nil
	}
	data, err := jsoninput.Encode(value)
	if err != nil {
		return nil, fmt.Errorf("encode output: %w", err)
	}
	return data, nil
}

func (f *Formatter) writeData(ctx context.Context, writer io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if f.filter == nil {
		return f.write(writer, data)
	}
	var value any
	if jsoninput.Decode(data, &value) != nil {
		return errors.New("--jq requires JSON output")
	}
	iter := f.filter.RunWithContext(ctx, value)
	count := 0
	var last any
	finish := func() error {
		if !f.options.ExitStatus {
			return nil
		}
		if count == 0 {
			return &ExitStatusError{Code: 4}
		}
		if last == nil || last == false {
			return &ExitStatusError{Code: 1}
		}
		return nil
	}
	for {
		value, ok := iter.Next()
		if !ok {
			return finish()
		}
		if err, ok := value.(error); ok {
			var halt *gojq.HaltError
			if errors.As(err, &halt) && halt.Value() == nil {
				return finish()
			}
			return fmt.Errorf("--jq evaluation failed: %w", err)
		}
		count++
		last = value
		if text, ok := value.(string); ok && f.options.JQRawOutput {
			if _, err := io.WriteString(writer, text+"\n"); err != nil {
				return err
			}
			continue
		}
		body, err := gojq.Marshal(value)
		if err != nil {
			return err
		}
		if err := f.writeJSON(writer, body); err != nil {
			return err
		}
	}
}

func (f *Formatter) write(writer io.Writer, data []byte) error {
	if jsoninput.Validate(data) != nil {
		return errors.New("server returned non-JSON data; use api --output FILE to save exact bytes")
	}
	return f.writeJSON(writer, data)
}

func (f *Formatter) writeJSON(writer io.Writer, data []byte) error {
	pretty := f.options.Pretty
	if f.options.Format == "text" {
		var value any
		if err := jsoninput.Decode(data, &value); err != nil {
			return err
		}
		if f.UsesText() {
			return WriteServer(writer, value)
		}
		switch value.(type) {
		case map[string]any, []any:
			pretty = true
		default:
			return WriteServer(writer, value)
		}
	}
	var out bytes.Buffer
	var err error
	if pretty {
		err = json.Indent(&out, data, "", "  ")
	} else {
		err = json.Compact(&out, data)
	}
	if err != nil {
		return err
	}
	out.WriteByte('\n')
	_, err = out.WriteTo(writer)
	return err
}

// ExitStatusError describes a successful jq evaluation whose predicate fails.
type ExitStatusError struct{ Code int }

func (e *ExitStatusError) Error() string {
	if e.Code == 4 {
		return "jq produced no result"
	}
	return "last jq result was false or null"
}
func IsPredicateStatus(err error) bool { var status *ExitStatusError; return errors.As(err, &status) }
