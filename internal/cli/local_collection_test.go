package cli

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
)

func TestCollectionCommandsAreOfflineAndUseSharedOutput(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	file := rootsmagicfake.New(t)
	server := grampsfake.New(t)
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "no-session.json")}
	out, _, err := execute(t, "", append(base, "collection", "people", file, "--all", "--jq", ".records[].name")...)
	if err != nil || out != "\"Alice Example\"\n\"Pat Example\"\n\"Jo Example\"\n" {
		t.Fatalf("offline list/jq: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "collection", "people", file, "--search", " ALICE  alternate", "--birth-year", "1880", "--result", "record", "--jq", ".records[0].raw.UniqueID")...)
	if err != nil || out != "\"snapshot-uuid-1\"\n" {
		t.Fatalf("full/filter: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "collection", "people", file, "--page-size", "1", "--format", "text")...)
	if err != nil || !strings.Contains(out, "Alice Example") || !strings.Contains(out, "1 of 3 records, incomplete; next page 2 (--page 2)") {
		t.Fatalf("text list: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "collection", "people", file, "--search", "ally", "--jq", "[.count, .total, .complete, .records[0].name]")...)
	if err != nil || out != "[1,1,true,\"Alice Example\"]\n" {
		t.Fatalf("nickname search: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "collection", "people", file, "--page-size", "2", "--limit", "3", "--jq", "[.count, .complete, .next_page]")...)
	if err != nil || out != "[3,true,null]\n" {
		t.Fatalf("limit across pages: %s %v", out, err)
	}
	huge := strconv.Itoa(math.MaxInt)
	out, _, err = execute(t, "", append(base, "collection", "people", file, "--page", huge, "--page-size", huge, "--jq", "[.count, .total, .complete]")...)
	if err != nil || out != "[0,3,false]\n" {
		t.Fatalf("page past the end: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "collection", "show", file, "person:1", "--result", "record", "--pretty")...)
	if err != nil || !strings.Contains(out, "\n  \"raw\"") || strings.Contains(out, "\"families\"") {
		t.Fatalf("raw person: %s %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "collection", "show", file, "person:1", "--jq", "[.events[], .families[].events[]? | .ref + \" \" + .role]")...)
	if err != nil || out != "[\"event:7 Primary\",\"event:9 Family\"]\n" {
		t.Fatalf("event roles missing from JSON: %s %v", out, err)
	}
	out, stderr, err := execute(t, "", append(base, "collection", "inspect", file, "--progress", "--jq", ".counts.person")...)
	if err != nil || out != "3\n" || !strings.Contains(stderr, "Read RootsMagic table") || len(server.Requests()) != 0 {
		t.Fatalf("inspect progress: %s %s %v", out, stderr, err)
	}
}

func TestCollectionExtractWritesPrivateBundleWithoutOverwriting(t *testing.T) {
	t.Parallel()
	file := rootsmagicfake.New(t)
	output := filepath.Join(t.TempDir(), "branch.json")
	args := []string{"collection", "extract", file, "--person", "person:1", "--ancestors", "1", "--output", output}
	if _, _, err := execute(t, "", args...); err != nil {
		t.Fatal(err)
	}
	b, err := collection.LoadBundle(t.Context(), output)
	if err != nil || len(b.Selected) != 3 {
		t.Fatalf("extract bundle: %+v %v", b, err)
	}
	info, _ := os.Stat(output)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("bundle permissions are not private")
	}
	if _, _, err := execute(t, "", args...); err == nil {
		t.Fatal("extract overwrote an existing bundle")
	}
}

func TestCollectionPersonLabelIsTheFirstPrimaryName(t *testing.T) {
	t.Parallel()
	file := rootsmagicfake.New(t, "INSERT INTO PersonTable VALUES(4,0,'snapshot-uuid-4','')", "INSERT INTO NameTable VALUES(41,4,'Robin','Alias','','','',1,0,0,0,''),(42,4,'Robin','First','','','',0,1,0,0,''),(43,4,'Robin','Second','','','',0,1,0,0,'')")
	out, _, err := execute(t, "", "collection", "people", file, "--search", "Robin", "--jq", ".records[].name")
	if err != nil || out != "\"Robin First\"\n" {
		t.Fatalf("person label is not the first primary name: %s %v", out, err)
	}
}

func TestCollectionRunnersValidateBeforeReading(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if _, err := runCollectionPeople(ctx, "missing", collection.ReadOptions{}, collection.PeopleOptions{}, resource.Paging{Page: 2, Size: 20, All: true}, false); err == nil || !strings.Contains(err.Error(), "page 1") {
		t.Fatalf("bad pagination reached reader: %v", err)
	}
	var stdout, stderr bytes.Buffer
	err := Run(ctx, "test", []string{"--error-format", "json", "collection", "show", rootsmagicfake.New(t), "person:999"}, Streams{Out: &stdout, Err: &stderr}, environment(t))
	var report resource.Object
	if decodeErr := jsoninput.Decode(stderr.Bytes(), &report); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if err == nil || stdout.Len() != 0 || !strings.Contains(report.Obj("error").Str("message"), "not found") {
		t.Fatalf("error output: %s %s %v", stdout.String(), stderr.String(), err)
	}
}

func TestCollectionFileFailuresRetainStructuredErrorCategories(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	directory := t.TempDir()
	for _, tc := range []struct {
		path, code string
	}{
		{directory, "invalid_input"},
		{filepath.Join(directory, "missing"), "filesystem"},
	} {
		out, diagnostics, err := execute(t, "", "--error-format", "json", "collection", "inspect", tc.path)
		var report resource.Object
		if decodeErr := jsoninput.Decode([]byte(diagnostics), &report); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		if err == nil || out != "" || report.Obj("error").Str("code") != tc.code {
			t.Fatalf("file failure lost category %s: %s, %v", tc.code, diagnostics, err)
		}
	}
}

func TestCollectionInspectWarnsOnlyForUninterpretedTablesWithRows(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	server := grampsfake.New(t)
	base := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "no-session.json")}
	empty := rootsmagicfake.New(t, `CREATE TABLE FutureTable(ID INTEGER, Payload BLOB);`)
	out, _, err := execute(t, "", append(base, "collection", "inspect", empty, "--jq", "[.complete, (.diagnostics | length)]")...)
	if err != nil || strings.Join(strings.Fields(out), "") != "[true,0]" {
		t.Fatalf("empty unsupported table was reported: %s %v", out, err)
	}
	populated := rootsmagicfake.New(t, `CREATE TABLE FutureTable(ID INTEGER, Payload BLOB); INSERT INTO FutureTable VALUES(1,X'1234');`)
	out, _, err = execute(t, "", append(base, "collection", "inspect", populated, "--jq", "[.complete, .diagnostics[].code]")...)
	if err != nil || strings.Join(strings.Fields(out), "") != `[false,"uninterpreted_table"]` {
		t.Fatalf("populated unsupported table was not reported: %s %v", out, err)
	}
}
