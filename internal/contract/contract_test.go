package contract_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/cli"
	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write"
)

type session struct {
	client *gramps.Client
	writer gramps.Writer
	// tokens is the login client currently sends, kept by control.
	tokens *gramps.Tokens
	// observe, when set, receives the request metrics of the client control
	// opened.
	observe   *func(gramps.RequestMetric)
	base      []string
	configDir string
	env       cli.Environment
}

// newSession gives the CLI a private configuration directory and none of the
// process GRAMPS_* settings, so contracts can run in parallel.
func newSession(t *testing.T, writer gramps.Writer, base []string) session {
	t.Helper()
	dir := t.TempDir()
	env := cli.ProcessEnvironment()
	env.ConfigDir = dir
	env.Getenv = func(key string) string {
		if key == "GRAMPS_CONFIG_DIR" {
			return dir
		}
		return ""
	}
	return session{client: writer.Client(), writer: writer, base: base, configDir: dir, env: env}
}

// open builds a client at rawURL that sends tokens, keeps them current
// across refreshes and, when observe is set, passes it each request metric.
func open(t *testing.T, rawURL string, timeout time.Duration, tokens *gramps.Tokens, observe *func(gramps.RequestMetric)) gramps.Writer {
	t.Helper()
	config := gramps.Config{URL: rawURL, Timeout: timeout, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: *tokens}, OnRefresh: func(refreshed gramps.Session) error {
		*tokens = refreshed.Tokens
		return nil
	}}
	if observe != nil {
		config.OnRequest = func(metric gramps.RequestMetric) {
			if *observe != nil {
				(*observe)(metric)
			}
		}
	}
	_, writer, err := gramps.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return writer
}

// login opens a client at rawURL that sends a fresh login for username.
func login(t *testing.T, rawURL string, timeout time.Duration, username, password string) gramps.Writer {
	t.Helper()
	tokens, err := signIn(t, rawURL, timeout, username, password)
	if err != nil {
		t.Fatal(err)
	}
	return open(t, rawURL, timeout, &tokens, nil)
}

// signIn signs in as username at rawURL. The server allows one sign-in a
// second from an address (api/resources/token.py:184), so a refusal with 429
// is retried for up to 30 seconds.
func signIn(t *testing.T, rawURL string, timeout time.Duration, username, password string) (gramps.Tokens, error) {
	t.Helper()
	anonymous, _, err := gramps.New(gramps.Config{URL: rawURL, Timeout: timeout, Version: "test", VerifiedVersion: schema.OpenAPIVersion})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		tokens, err := anonymous.Login(t.Context(), username, password)
		var limited *gramps.APIError
		if !errors.As(err, &limited) || limited.StatusCode != http.StatusTooManyRequests || time.Now().After(deadline) {
			return tokens, err
		}
		time.Sleep(1100 * time.Millisecond)
	}
}

// connect opens a client at rawURL that sends the controlling client's
// current login.
func (s session) connect(t *testing.T, rawURL string, timeout time.Duration) gramps.Writer {
	t.Helper()
	tokens := *s.tokens
	return open(t, rawURL, timeout, &tokens, nil)
}

// control makes a client at rawURL that sends tokens the session's
// controlling client, following its refreshes so connect copies its current
// login.
func (s *session) control(t *testing.T, rawURL string, timeout time.Duration, tokens gramps.Tokens) {
	t.Helper()
	s.tokens, s.observe = &tokens, new(func(gramps.RequestMetric))
	s.writer = open(t, rawURL, timeout, s.tokens, s.observe)
	s.client = s.writer.Client()
}

func (s session) sharedWriteLockPath() string {
	return filepath.Join(s.configDir, "write.lock")
}

func (s session) run(t *testing.T, input string, args ...string) []byte {
	t.Helper()
	var output, diagnostics bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := cli.Run(ctx, "contract-test", append(slices.Clone(s.base), args...), cli.Streams{In: strings.NewReader(input), Out: &output, Err: &diagnostics}, s.env); err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, diagnostics.String())
	}
	return output.Bytes()
}

func (s session) command(t *testing.T, input string, args ...string) resource.Object {
	t.Helper()
	var result resource.Object
	if err := jsoninput.Decode(s.run(t, input, args...), &result); err != nil {
		t.Fatalf("%s returned an invalid JSON object: %v", args[0], err)
	}
	return result
}

// written runs a write that must report an outcome and returns its summary, the document under result.
func (s session) written(t *testing.T, input string, args ...string) resource.Object {
	t.Helper()
	report := s.command(t, input, args...)
	if report["outcome"] == nil {
		t.Fatalf("%s printed no write outcome: %v", strings.Join(args, " "), report)
	}
	return report.Obj("result")
}

func (s session) stored(t *testing.T, kind resource.Type, handle string) resource.Object {
	t.Helper()
	record, err := resource.Stored(t.Context(), s.client, kind, handle)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestGrampsWebContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	var personHandle string
	t.Run("people create, lookup and edit with normalized names", func(t *testing.T) {
		created := s.command(t, "", "people", "create", "--given", "Maria", "--surname", "Sample", "--alternate-name", "Mary|Sample")
		personHandle = created.Obj("result").Str("handle")
		person := s.stored(t, resource.People, personHandle)
		if created["verified"] != true || person.Str("gramps_id") == "" || person.Str("gender") != "2" || person["_class"] != nil {
			t.Fatalf("creation did not survive server normalization: %v", person)
		}
		for _, ref := range []string{personHandle, person.Str("gramps_id")} {
			got := s.command(t, "", "people", "get", ref)
			if !reflect.DeepEqual(got, person) {
				t.Fatalf("lookup %s did not return the stored record", ref)
			}
		}
		alias := resource.List(person["alternate_names"])
		s.command(t, "", "people", "edit", person.Str("gramps_id"), "--given", "Maria Anna", "--gender", "female")
		updated := s.stored(t, resource.People, personHandle)
		if updated.Obj("primary_name").Str("first_name") != "Maria Anna" || updated.Str("gender") != "0" || !reflect.DeepEqual(resource.List(updated["alternate_names"]), alias) {
			t.Fatalf("edit changed an unselected alias or lost selected fields: %v", updated)
		}
	})
	if personHandle == "" {
		t.Fatal("person creation must succeed before link workflows")
	}
	t.Run("persistent external person identifiers", func(t *testing.T) {
		checkPersistentNativePersonIdentities(t, s, personHandle)
	})
	t.Run("note text and deduplicated subject links", func(t *testing.T) {
		text := "\t  Transcript: Maria & Anna\n second line \n\n"
		person := s.stored(t, resource.People, personHandle)
		note := s.written(t, text, "notes", "create", "--text", "@-", "--type", "Transcript", "--to", "person:"+personHandle, "--to", "person:"+person.Str("gramps_id"))
		stored := s.stored(t, resource.Notes, note.Str("handle"))
		if stored.Obj("text").Str("string") != text || stored.Str("type") != "Transcript" {
			t.Fatalf("note type or whitespace was normalized incorrectly: %v", stored)
		}
		links, _ := s.stored(t, resource.People, personHandle)["note_list"].([]any)
		if len(links) != 1 || links[0] != note.Str("handle") {
			t.Fatalf("duplicate subject references produced wrong links: %v", links)
		}
	})
	t.Run("standalone preformatted Unicode styles", func(t *testing.T) {
		checkNativeUnicodeNoteStyles(t, s)
	})
	t.Run("native task tag, description and attributes", func(t *testing.T) {
		checkNativeTaskRepresentation(t, s, personHandle)
	})
	t.Run("named tags and type-selected attributes", func(t *testing.T) {
		checkNativeNamedTagsAndAttributes(t, s, personHandle)
	})
	t.Run("preview leaves full stored records unchanged", func(t *testing.T) {
		before := s.stored(t, resource.People, personHandle)
		preview := s.command(t, "", "people", "edit", personHandle, "--surname", "Examford", "--dry-run")
		if preview["dry_run"] != true || !reflect.DeepEqual(before, s.stored(t, resource.People, personHandle)) {
			t.Fatal("preview modified the stored record")
		}
	})
	t.Run("pagesize alone is exhaustive; page enables pagination", func(t *testing.T) {
		checkNativeSourcePagination(t, s)
	})
	t.Run("secondary item selection retains native name evidence", func(t *testing.T) {
		checkNativeNameEvidenceSelection(t, s, personHandle)
	})
	t.Run("generic field patches and idempotent handle lists", func(t *testing.T) {
		checkNativeGenericPersonPatches(t, s, personHandle)
	})
	t.Run("explicit event and repository reference operations", func(t *testing.T) {
		checkNativeReferenceOperations(t, s, personHandle)
	})
	t.Run("exhaustive projected CLI reads retain completeness", func(t *testing.T) {
		checkNativeProjectedReadCompleteness(t, s)
	})
	t.Run("readable Gregorian dates retain native precision and sort values", func(t *testing.T) {
		checkNativeGregorianDateWrites(t, s)
	})
	t.Run("family writes maintain reciprocal parent and child links", func(t *testing.T) {
		checkNativeReciprocalFamilyWrites(t, s, personHandle)
	})
}

func checkPersistentNativePersonIdentities(t *testing.T, s session, personHandle string) {
	t.Helper()
	result := s.command(t, "", "people", "edit", personHandle, "--external-id", "ancestry:100:1030:200", "--external-id", "familysearch:test-123", "--external-id", "https://www.wikitree.com/wiki/Example-12")
	person := s.stored(t, resource.People, personHandle)
	ids, err := resource.PersonExternalIdentities(person)
	if err != nil || result["verified"] != true || len(ids) != 3 {
		t.Fatal("external identifiers lost during normalization", person, err)
	}
	repeat := s.command(t, "", "people", "edit", personHandle, "--external-id", "ancestry:100:1030:200", "--external-id", "familysearch:TEST-123", "--external-id", "wikitree:Example-12")
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("repeated IDs changed person", repeat)
	}
}

func checkNativeUnicodeNoteStyles(t *testing.T, s session) {
	t.Helper()
	note := s.written(t, "", "notes", "create", "--text", "é界: transcript\n", "--preformatted",
		"--style", "bold=0:2", "--style", "link=0:2=https://example.org/original")
	stored := s.stored(t, resource.Notes, note.Str("handle"))
	styles := resource.List(stored.Obj("text")["tags"])
	if stored.Str("format") != "1" || stored.Obj("text").Str("string") != "é界: transcript\n" || len(styles) != 2 || styles[0].Str("name") != "bold" || styles[0].Str("value") != "1" || styles[1].Str("value") != "https://example.org/original" {
		t.Fatalf("native styles did not survive readback: %v", stored)
	}
	edited := s.command(t, "  é界: revised\n", "notes", "edit", note.Str("handle"), "--text", "@-", "--type", "Transcript", "--preformatted=false", "--result", "record")
	if edited.Obj("text").Str("string") != "  é界: revised\n" || edited.Str("format") != "0" || len(resource.List(edited.Obj("text")["tags"])) != 2 {
		t.Fatalf("friendly note edit lost native styles: %v", edited)
	}
	edited = s.command(t, "", "notes", "edit", note.Str("handle"),
		"--input", `{"format":1,"text":{"tags":[{"name":"italic","value":null,"ranges":[[0,2]]}]}}`,
		"--text", "é界: typed", "--preformatted=false", "--set", "text.string=é界: last", "--result", "record")
	// --result record is native; style names require the rendered record.
	if edited.Str("_class") != "Note" {
		t.Fatal("record result was not the native record", edited)
	}
	edited = s.stored(t, resource.Notes, note.Str("handle"))
	styles = resource.List(edited.Obj("text")["tags"])
	if edited.Obj("text").Str("string") != "é界: last" || edited.Str("format") != "0" || len(styles) != 1 || styles[0].Str("name") != "italic" || styles[0]["value"] != nil {
		t.Fatal("typed text discarded input styles before native readback", edited)
	}
	edited = s.command(t, "", "notes", "edit", note.Str("handle"), "--input", `{"text":{"tags":[]}}`, "--text", "Cleared", "--result", "record")
	if edited.Obj("text").Str("string") != "Cleared" || len(resource.List(edited.Obj("text")["tags"])) != 0 {
		t.Fatal("typed text discarded the explicit native style clear", edited)
	}
}

func checkNativeTaskRepresentation(t *testing.T, s session, personHandle string) {
	t.Helper()
	text := "  Check the parish register\n"
	task := s.written(t, text, "tasks", "create", "Find baptism", "--text", "@-", "--subject", "person:"+personHandle, "--priority", "high")
	shown := s.command(t, "", "tasks", "show", task.Str("handle"))
	descriptions := resource.List(shown["descriptions"])
	if len(descriptions) != 1 || descriptions[0].Obj("note").Obj("text").Str("string") != text || len(resource.List(descriptions[0]["subjects"])) != 1 {
		t.Fatal("native task view missing description or subject", shown)
	}
	filtered := s.command(t, "", "tasks", "list", "--subject", "person:"+personHandle, "--status", "Open", "--priority", "high", "--all")
	if filtered.Str("total") != "1" || filtered["complete"] != true {
		t.Fatal("native task filter totals incorrect", filtered)
	}
	if task.Str("status") != "Open" || task.Str("priority") != "high" {
		t.Fatalf("new task conventions changed: %v", task)
	}
	stored := s.stored(t, resource.Sources, task.Str("handle"))
	notes, _ := stored["note_list"].([]any)
	if len(notes) != 1 {
		t.Fatalf("task does not have one description note: %v", stored)
	}
	description := s.stored(t, resource.Notes, fmt.Sprint(notes[0]))
	if description.Obj("text").Str("string") != text || description.Str("type") != "To Do" {
		t.Fatalf("task description changed: %v", description)
	}
	tags, _ := stored["tag_list"].([]any)
	if len(tags) != 1 || s.stored(t, resource.Tags, fmt.Sprint(tags[0])).Str("name") != "ToDo" {
		t.Fatalf("task was not linked to its native tag: %v", stored)
	}
	updated := s.written(t, "", "tasks", "edit", task.Str("gramps_id"), "--status", "in progress", "--priority", "low")
	if updated.Str("status") != "In Progress" || updated.Str("priority") != "low" {
		t.Fatalf("task attributes were not normalized and verified: %v", updated)
	}
}

func checkNativeNamedTagsAndAttributes(t *testing.T, s session, personHandle string) {
	t.Helper()
	tag := s.written(t, "", "tags", "create", "--name", "Reviewed", "--color", "#008000")
	s.command(t, "", "people", "edit", personHandle, "--attribute", "Occupation=Weaver", "--add", "tag_list=name:Reviewed")
	result := s.stored(t, resource.People, personHandle)
	found := false
	for _, attr := range resource.List(result["attribute_list"]) {
		if attr.Str("type") == "Occupation" && attr.Str("value") == "Weaver" {
			found = true
		}
	}
	if !found {
		t.Fatal("native attribute missing", result)
	}
	tags, _ := result["tag_list"].([]any)
	if !slices.Contains(tags, any(tag.Str("handle"))) {
		t.Fatal("named tag did not resolve", result)
	}
	repeat := s.command(t, "", "people", "edit", personHandle, "--attribute", "Occupation=Weaver")
	if repeat.Str("outcome") != "unchanged" {
		t.Fatal("attribute repeat changed record", repeat)
	}
	s.command(t, "", "people", "edit", personHandle, "--remove-attribute", "Occupation", "--remove", "tag_list=name:Reviewed")
}

func checkNativeSourcePagination(t *testing.T, s session) {
	t.Helper()
	step, err := write.Create(resource.Sources, resource.Object{"_class": "Source", "title": "Ordinary source"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testWriteRuntime(t, s.writer).Execute(t.Context(), []write.Step{step}); err != nil {
		t.Fatal(err)
	}
	query := url.Values{"pagesize": {"1"}, "keys": {"handle,gramps_id"}}
	for _, paged := range []bool{false, true} {
		if paged {
			query.Set("page", "1")
		}
		response, err := s.client.Get(t.Context(), "sources/", query)
		if err != nil {
			t.Fatal(err)
		}
		var records []resource.Object
		if err := jsoninput.Decode(response.Body, &records); err != nil {
			t.Fatal(err)
		}
		want := 2
		if paged {
			want = 1
		}
		if len(records) != want || response.Header.Get("X-Total-Count") != "2" {
			t.Fatalf("pagination contract changed: records=%d total=%s", len(records), response.Header.Get("X-Total-Count"))
		}
	}
}

func checkNativeNameEvidenceSelection(t *testing.T, s session, personHandle string) {
	t.Helper()
	person := s.stored(t, resource.People, personHandle)
	source := s.written(t, "", "sources", "create", "--title", "Name register")
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "12")
	listed := s.command(t, "", "people", "items", person.Str("handle"), "--list", "alternate_names")
	rows := resource.List(listed["records"])
	if len(rows) != 1 {
		t.Fatal("native name selector missing", listed)
	}
	edited := s.command(t, "", "people", "edit-item", person.Str("handle"), "--list", "alternate_names", "--select", rows[0].Str("selector"), "--set", "first_name=Mary Ann", "--add", "citation_list="+citation.Str("gramps_id"), "--result", "record")
	names := resource.List(edited["alternate_names"])
	if len(names) != 1 || names[0].Str("first_name") != "Mary Ann" {
		t.Fatal("native item changed wrong name", edited)
	}
	evidence, _ := names[0]["citation_list"].([]any)
	if len(evidence) != 1 || evidence[0] != citation.Str("handle") {
		t.Fatal("native item evidence missing", edited)
	}
}

func checkNativeGenericPersonPatches(t *testing.T, s session, personHandle string) {
	t.Helper()
	source := s.written(t, "", "sources", "create", "--set", "title=Parish register", "--set", "author=Archive")
	citation := s.written(t, "", "citations", "create", "--set", "source_handle="+source.Str("gramps_id"), "--set", "page=Volume 2, page 12", "--set", "confidence=3")
	if stored := s.stored(t, resource.Citations, citation.Str("handle")); stored.Str("source_handle") != source.Str("handle") {
		t.Fatalf("generic citation did not resolve its source: %v", stored)
	}
	note := s.written(t, "", "notes", "create", "--set", "text.string=  Evidence transcription\n", "--set", "type=Transcript")
	tag := s.written(t, "", "tags", "create", "--set", "name=Contract evidence")
	person := s.stored(t, resource.People, personHandle)
	args := []string{"people", "edit", personHandle, "--input", `{"primary_name":{"first_name":"Input"}}`, "--set", "primary_name.first_name=Maria", "--set", "primary_name.first_name=Maria Anna", "--add", "primary_name.citation_list=" + citation.Str("gramps_id"), "--add", "primary_name.citation_list=" + citation.Str("handle"), "--add", "note_list=" + note.Str("gramps_id"), "--add", "tag_list=" + tag.Str("handle")}
	preview := s.command(t, "", append(slices.Clone(args), "--dry-run")...)
	if preview["dry_run"] != true || !reflect.DeepEqual(person, s.stored(t, resource.People, personHandle)) {
		t.Fatal("generic preview modified the person")
	}
	s.command(t, "", args...)
	updated := s.stored(t, resource.People, personHandle)
	if updated.Obj("primary_name").Str("first_name") != "Maria Anna" || !reflect.DeepEqual(updated["alternate_names"], person["alternate_names"]) || !reflect.DeepEqual(updated.Obj("primary_name")["citation_list"], []any{citation.Str("handle")}) {
		t.Fatalf("generic nested update lost fields or created duplicate citations: %v", updated)
	}
	if repeated := s.command(t, "", args...); repeated.Str("outcome") != "unchanged" {
		t.Fatalf("repeated generic mutation was not a no-op: %v", repeated)
	}
	removed := s.command(t, "", "people", "edit", personHandle, "--remove", "primary_name.citation_list="+citation.Str("gramps_id"))
	links, ok := s.stored(t, resource.People, personHandle).Obj("primary_name")["citation_list"].([]any)
	if removed.Str("outcome") != "updated" || !ok || len(links) != 0 {
		t.Fatal("generic citation removal failed")
	}
}

func checkNativeReferenceOperations(t *testing.T, s session, personHandle string) {
	t.Helper()
	repository := s.written(t, "", "repositories", "create", "--set", "name=Parish archive", "--set", "type=Archive")
	source := s.written(t, "", "sources", "create", "--set", "title=Archive register", "--link-add", `reporef_list={"ref":"`+repository.Str("gramps_id")+`","media_type":"Book","call_number":"A 12"}`)
	if refs := resource.List(s.stored(t, resource.Sources, source.Str("handle"))["reporef_list"]); len(refs) != 1 || refs[0].Str("ref") != repository.Str("handle") || refs[0].Str("call_number") != "A 12" {
		t.Fatalf("repository reference changed: %v", refs)
	}
	event := s.written(t, "", "events", "create", "--set", "type=Census", "--set", "description=Household schedule")
	add := []string{"people", "edit", personHandle, "--link-add", `event_ref_list={"ref":"` + event.Str("gramps_id") + `","role":"Witness"}`}
	s.command(t, "", add...)
	if repeated := s.command(t, "", add...); repeated.Str("outcome") != "unchanged" {
		t.Fatalf("repeated event link wrote again: %v", repeated)
	}
	s.command(t, "", "people", "edit", personHandle, "--link-replace", `event_ref_list={"match":{"ref":"`+event.Str("gramps_id")+`","role":"Witness"},"value":{"role":"Informant","private":true}}`)
	refs := resource.List(s.stored(t, resource.People, personHandle)["event_ref_list"])
	if len(refs) != 1 || refs[0].Str("role") != "Informant" || refs[0]["private"] != true {
		t.Fatalf("event role replacement failed: %v", refs)
	}
	s.command(t, "", "people", "edit", personHandle, "--link-remove", `event_ref_list={"ref":"`+event.Str("gramps_id")+`","role":"Informant"}`)
}

func checkNativeProjectedReadCompleteness(t *testing.T, s session) {
	t.Helper()
	page := s.command(t, "", "sources", "list", "--all", "--page-size", "1", "--keys", "title")
	records := resource.List(page["records"])
	if page["complete"] != true || page["page"] != nil || page["next_page"] != nil || len(records) < 3 || page.Str("count") != page.Str("total") {
		t.Fatalf("exhaustive read lost total/completeness: %v", page)
	}
	for _, record := range records {
		if len(record) != 1 || record["title"] == nil {
			t.Fatalf("projection leaked internal handle or omitted title: %v", record)
		}
	}
}

func checkNativeGregorianDateWrites(t *testing.T, s session) {
	t.Helper()
	event := s.command(t, "", "events", "create", "--set", "type=Birth", "--set", "date=2000-01-01", "--result", "record")
	if date := event.Obj("date"); date.Str("sortval") != "2451545" || dates.DateText(date) != "2000-01-01" {
		t.Fatalf("native date sort value/precision changed: %v", date)
	}
	updated := s.command(t, "", "events", "edit", event.Str("handle"), "--set", "date=estimated about 1880-02", "--result", "record")
	if dates.DateText(updated.Obj("date")) != "estimated about 1880-02" {
		t.Fatalf("date normalization changed partial precision/modifiers: %v", updated.Obj("date"))
	}
	listed := s.command(t, "", "events", "list", "--all", "--query", "gramps_id="+event.Str("gramps_id"))
	rows := resource.List(listed["records"])
	if len(rows) != 1 || rows[0].Str("date") == "" || rows[0].Str("type") != "Birth" {
		t.Fatalf("profile summary lost readable date/type: %v", listed)
	}
	cleared := s.command(t, "", "events", "edit", event.Str("handle"), "--set", "date=", "--result", "record")
	if dates.DateText(cleared.Obj("date")) != "" || cleared.Obj("date").Str("sortval") != "0" {
		t.Fatalf("date clear failed: %v", cleared.Obj("date"))
	}
}

func checkNativeReciprocalFamilyWrites(t *testing.T, s session, personHandle string) {
	t.Helper()
	father := s.written(t, "", "people", "create", "--given", "Father")
	child := s.written(t, "", "people", "create", "--given", "Child")
	otherParent := s.written(t, "", "people", "create", "--given", "Other parent")
	otherChild := s.written(t, "", "people", "create", "--given", "Other child")
	created := s.written(t, "", "families", "create", "--father", father.Str("gramps_id"), "--mother", personHandle, "--child", child.Str("gramps_id"))
	family := created.Str("handle")
	checkLink := func(person, list string, present bool) {
		t.Helper()
		links, ok := s.stored(t, resource.People, person)[list].([]any)
		if !ok || slices.Contains(links, any(family)) != present {
			t.Fatalf("person %s %s did not reflect the family write: %v", person, list, links)
		}
	}
	checkLink(father.Str("handle"), "family_list", true)
	checkLink(personHandle, "family_list", true)
	checkLink(child.Str("handle"), "parent_family_list", true)
	s.command(t, "", "families", "set-parent", family, "--mother", otherParent.Str("gramps_id"))
	checkLink(personHandle, "family_list", false)
	checkLink(otherParent.Str("handle"), "family_list", true)
	s.command(t, "", "families", "replace-child", family, child.Str("gramps_id"), "--input", `{"ref":"`+otherChild.Str("gramps_id")+`","frel":"Adopted"}`)
	checkLink(child.Str("handle"), "parent_family_list", false)
	checkLink(otherChild.Str("handle"), "parent_family_list", true)
	s.command(t, "", "families", "add-child", family, child.Str("gramps_id"))
	checkLink(child.Str("handle"), "parent_family_list", true)
	s.command(t, "", "families", "remove-child", family, child.Str("gramps_id"))
	checkLink(child.Str("handle"), "parent_family_list", false)
	if repeated := s.command(t, "", "families", "set-parent", family, "--mother", otherParent.Str("gramps_id")); repeated.Str("outcome") != "unchanged" {
		t.Fatalf("repeating the recorded parent was not a no-op: %v", repeated)
	}
}

func TestContainerPortRequiresOneLocalEndpoint(t *testing.T) {
	for _, test := range []struct {
		port string
		ok   bool
	}{
		{"127.0.0.1:54321\n", true},
		{"192.0.2.1:8003", false},
		{"0.0.0.0:54321", false},
		{"127.0.0.1:54321\n[::]:54321", false},
		{"127.0.0.1:", false},
		{"127.0.0.1:0", false},
		{"127.0.0.1:70000", false},
		{"", false},
	} {
		got, err := localServerURL(test.port)
		if (err == nil) != test.ok || test.ok && got != "http://127.0.0.1:54321" {
			t.Fatalf("localServerURL(%q) = %q, %v", test.port, got, err)
		}
	}
}

func TestSessionHandlesLoginWithoutJSONOutput(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token/":
			var login map[string]string
			if json.NewDecoder(r.Body).Decode(&login) != nil || r.Method != "POST" || login["username"] != "Alice" || login["password"] != "test-password" {
				t.Error("incorrect temporary login")
				w.WriteHeader(400)
				return
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"access_token":"test-access","refresh_token":"test-refresh"}`))
		case "/api/metadata/server/":
			testcheck.Check(t).Result(fmt.Fprintf(w, `{"gramps_webapi":{"version":%q}}`, schema.OpenAPIVersion+".0"))
		case "/api/tags/t1":
			if r.Header.Get("Authorization") != "Bearer test-access" {
				t.Error("command did not load its temporary session")
			}
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"t1","name":"ToDo"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "session.json")
	s := newSession(t, gramps.Writer{}, []string{"--url", server.URL, "--config", path})
	if output := s.run(t, "test-password\n", "auth", "login", "--username", "Alice", "--password", "@-"); len(output) != 0 {
		t.Fatal("login exposed unexpected output")
	}
	if record := s.command(t, "", "tags", "get", "t1"); record.Str("name") != "ToDo" {
		t.Fatal("record command did not decode its output")
	}
}
