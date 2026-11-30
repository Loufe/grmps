package output

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFormatterKeepsExactJSONAndStreamsFilteredValues(t *testing.T) {
	for _, test := range []struct {
		options     Options
		input, want string
	}{
		{Options{}, ` { "number": 9007199254740993, "text": "A & B" } `, "{\"number\":9007199254740993,\"text\":\"A & B\"}\n"},
		{Options{Pretty: true}, `{"number":9007199254740993}`, "{\n  \"number\": 9007199254740993\n}\n"},
		{Options{Query: ".number + 1"}, `{"number":9007199254740993}`, "9007199254740994\n"},
		{Options{Query: ".[] | .handle"}, `[{"handle":"h1"},{"handle":"h2"}]`, "\"h1\"\n\"h2\"\n"},
		{Options{Query: "empty"}, `{}`, ""},
		{Options{Query: "halt"}, `{}`, ""},
		{Options{Query: ".", Pretty: true}, `{"value":1}`, "{\n  \"value\": 1\n}\n"},
	} {
		t.Run(test.options.Query+test.input, func(t *testing.T) {
			f, err := New(test.options)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := f.Write(context.Background(), &out, jsontext.Value(test.input)); err != nil || out.String() != test.want {
				t.Fatalf("format/filter changed data: %q, %v (want %q)", out.String(), err, test.want)
			}
		})
	}
}

func TestFormatterReportsInvalidFiltersAndEvaluationErrors(t *testing.T) {
	for _, query := range []string{".[", "unknown_function"} {
		if _, err := New(Options{Query: query}); err == nil {
			t.Fatalf("invalid query accepted: %s", query)
		}
	}
	f, _ := New(Options{Query: ".value | .[]"})
	var out bytes.Buffer
	if err := f.Write(context.Background(), &out, jsontext.Value(`{"value":1}`)); err == nil || !strings.Contains(err.Error(), "--jq evaluation failed") {
		t.Fatalf("evaluation error ignored: %v", err)
	}
	if err := f.Write(context.Background(), &out, jsontext.Value("not JSON")); err == nil || !strings.Contains(err.Error(), "requires JSON") {
		t.Fatalf("non-JSON query input accepted: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	f, _ = New(Options{Query: "def loop: loop; loop"})
	if err := f.Write(ctx, &out, jsontext.Value(`{}`)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("infinite filter ignored cancellation: %v", err)
	}
}

func TestFormatterRejectsMalformedJSONBeforeWriting(t *testing.T) {
	for _, options := range []Options{{}, {Query: "."}} {
		formatter, err := New(options)
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range []string{`{"x":0,"x":1}`, "{\"x\":\"\xff\"}"} {
			var out bytes.Buffer
			if err := formatter.Write(t.Context(), &out, jsontext.Value(body)); err == nil || out.Len() != 0 {
				t.Fatal("malformed JSON was written", out.String(), err)
			}
		}
	}
}

func TestJQRawStringsAndPredicateExitStatus(t *testing.T) {
	for _, tc := range []struct {
		query, want string
		code        int
	}{
		{`.text`, "A\nB\n", 0}, {`.items[]`, "true\nfalse\n", 1}, {`null`, "null\n", 1}, {`empty`, "", 4}, {`false, 42`, "false\n42\n", 0},
	} {
		f, err := New(Options{Query: tc.query, JQRawOutput: true, ExitStatus: true})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = f.Write(context.Background(), &out, jsontext.Value(`{"text":"A\nB","items":[true,false]}`))
		var status *ExitStatusError
		code := 0
		if errors.As(err, &status) {
			code = status.Code
		} else if err != nil {
			t.Fatal(err)
		}
		if code != tc.code || out.String() != tc.want {
			t.Fatalf("%s: output %q status %d", tc.query, out.String(), code)
		}
	}
}

func TestAutoFormatSelectsTextOnlyForTerminalReading(t *testing.T) {
	for _, tc := range []struct {
		options Options
		text    bool
	}{
		{Options{Terminal: true}, true},
		{Options{Format: "auto", Terminal: true}, true},
		{Options{Format: "auto"}, false},
		{Options{Format: "json", Terminal: true}, false},
		{Options{Format: "text"}, true},
		{Options{Terminal: true, Pretty: true}, false},
		{Options{Terminal: true, Query: "."}, false},
	} {
		formatter, err := New(tc.options)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := formatter.Write(t.Context(), &out, jsontext.Value(`{"gramps_id":"I1"}`)); err != nil {
			t.Fatal(err)
		}
		if text := !strings.HasPrefix(out.String(), "{"); text != tc.text {
			t.Errorf("%+v selected text=%v: %q", tc.options, text, out.String())
		}
	}
}
