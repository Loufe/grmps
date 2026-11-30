package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
)

func TestFormattingFailureKeepsTypedNoOpReceipt(t *testing.T) {
	t.Parallel()
	for _, raw := range []bool{false, true} {
		fake, base := recordServer(t)
		fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Same"}`)
		args := append(slices.Clone(base), "sources", "edit", "S1", "--title", "Same", "--jq", `error("stop")`, "--error-format", "json")
		if raw {
			args = append(args, "--result", "record")
		}
		out, diagnostic, err := execute(t, "", args...)
		var result resource.Object
		if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &result) != nil || result.Str("outcome") != "unchanged" || result["verified"] != true || result["execution_completed"] != true || len(resource.List(result["affected"])) != 0 || len(mutations(fake.Requests())) != 0 {
			t.Fatal("no-op receipt lost", diagnostic, err)
		}
	}
}

func TestDeleteAndAPIFileOutputFailuresKeepTypedReceipts(t *testing.T) {
	t.Parallel()
	for _, api := range []bool{false, true} {
		fake, base := recordServer(t)
		fake.SeedJSON(t, "sources", `{"handle":"s","gramps_id":"S1","title":"Source"}`)
		args := []string{"sources", "delete", "S1"}
		want := "deleted"
		if api {
			args = []string{"api", "POST", "sources/", "--data", `{"handle":"new","title":"New"}`, "--output", filepath.Join(t.TempDir(), "response.json")}
			want = "updated"
		} else {
			args = confirmedArgs(t, base, args...)
		}
		args = append(append(base, args...), "--jq", `error("stop")`, "--error-format", "json")
		out, diagnostic, err := execute(t, "", args...)
		var result resource.Object
		if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &result) != nil || result.Str("outcome") != want || result["execution_completed"] != true || len(mutations(fake.Requests())) != 1 {
			t.Fatal("write receipt lost", diagnostic, err)
		}
	}
}

func TestOutputPayloadDoesNotDetermineExecutionState(t *testing.T) {
	t.Parallel()
	a := &app{env: environment(t)}
	cmd := a.command("test")
	cmd.SetContext(context.Background())
	cmd.SetOut(brokenOutput{})
	var diagnostic bytes.Buffer
	cmd.SetErr(&diagnostic)
	value := resource.Object{"outcome": "created", "affected": []planmodel.Record{{Type: "source", Handle: "pretend"}}, "verified": true}
	err := a.outputValue(cmd, value)
	var failure *outputError
	if !errors.As(err, &failure) || !errors.Is(err, io.ErrClosedPipe) || failure.Result != nil {
		t.Fatal("payload invented a write receipt", err)
	}
}

func TestNoteEditRendersTypedResultAndKeepsReceipt(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "notes", `{"handle":"n","gramps_id":"N1","type":"Research","text":{"string":"Old","tags":[]},"future":"keep"}`)
	out, _, err := execute(t, "", append(base, "notes", "edit", "N1", "--text", "New", "--result", "record")...)
	var note resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &note) != nil || note.Str("handle") != "n" || note.Obj("text").Str("string") != "New" || note.Str("future") != "keep" || note["Value"] != nil {
		t.Fatal("typed result escaped into output", out, err)
	}
	out, diagnostic, err := execute(t, "", append(base, "notes", "edit", "N1", "--text", "Final", "--jq", `error("stop")`, "--error-format", "json")...)
	var receipt resource.Object
	if err == nil || out != "" || jsoninput.Decode([]byte(diagnostic), &receipt) != nil || receipt.Str("outcome") != "updated" || receipt["execution_completed"] != true {
		t.Fatal("note edit lost receipt", diagnostic, err)
	}
}
