package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/write/lock"
)

func seedUnlinkNotes(t *testing.T, server *grampsfake.Server) {
	t.Helper()
	for _, id := range []string{"1", "2", "5"} {
		server.SeedJSON(t, "notes", `{"handle":"n`+id+`","gramps_id":"N`+id+`","type":"General","text":{"string":"Note `+id+`","tags":[]}}`)
	}
	server.SeedJSON(t, "notes", `{"handle":"n3","gramps_id":"N3","type":"General","text":{"string":"Linked","tags":[]}}`)
	server.SeedJSON(t, "notes", `{"handle":"n4","gramps_id":"N4","type":"General","text":{"string":"See Linked","tags":[{"name":"link","value":"gramps://Note/handle/n3","ranges":[[4,10]]}]}}`)
	server.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Birth","note_list":["n1","n2","n5"]}`)
	server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","note_list":[],"primary_name":{"note_list":["n1","n5"],"future":"keep"}}`)
}

func TestNotesDeleteUnlinksEveryOwner(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	seedUnlinkNotes(t, server)
	out, _, err := execute(t, "", append(base, "notes", "delete", "N1", "--dry-run")...)
	if err != nil || !strings.Contains(out, `"can_apply":false`) {
		t.Fatal("a referenced note was deletable without --unlink", out, err)
	}
	preview := executeImport(t, base, "notes", "delete", "N1", "N2", "--unlink", "--dry-run")
	if preview["can_apply"] != true || preview.Str("record_changes") != "4" {
		t.Fatal("unlink preview", preview)
	}
	out, _, err = execute(t, "", append(base, "notes", "delete", "N1", "N2", "--unlink", "--expect", preview.Str("review_hash"))...)
	if err != nil || !strings.Contains(out, `"verified":true`) || server.Record(resource.Notes, "n1") != nil || server.Record(resource.Notes, "n2") != nil {
		t.Fatal("unlinked deletion", out, err)
	}
	if strings.Count(out, `"handle":"e1"`) != 1 {
		t.Fatal("an owner both deletions changed was not reported once", out)
	}
	if event := server.Record(resource.Events, "e1"); !slices.Equal(event["note_list"].([]any), []any{"n5"}) {
		t.Fatal("event kept a deleted note", event)
	}
	if person := server.Record(resource.People, "p1"); person.Obj("primary_name").Str("future") != "keep" || len(person.Obj("primary_name")["note_list"].([]any)) != 1 {
		t.Fatal("nested owner was not cleaned exactly", person)
	}
	out, _, err = execute(t, "", append(base, "notes", "delete", "N3", "--unlink", "--dry-run")...)
	if err != nil || !strings.Contains(out, `"can_apply":false`) {
		t.Fatal("a note linked from another note was deletable", out, err)
	}
	server.SeedJSON(t, "notes", `{"handle":"n6","gramps_id":"N6","type":"General","text":{"string":"Repeated","tags":[]}}`)
	server.SeedJSON(t, "citations", `{"handle":"c1","gramps_id":"C1","note_list":["n6","n6"]}`)
	out, _, err = execute(t, "", append(base, "notes", "delete", "N6", "--unlink", "--dry-run")...)
	if err != nil || !strings.Contains(out, `"can_apply":false`) {
		t.Fatal("a note listed twice by one owner was deletable", out, err)
	}
	preview = executeImport(t, base, "notes", "delete", "N5", "--unlink", "--dry-run")
	before := len(mutations(server.Requests()))
	_, _, err = execute(t, "", append(base, "notes", "delete", "N5", "--unlink", "--max-record-changes", "2", "--expect", preview.Str("review_hash"))...)
	if err == nil || !strings.Contains(err.Error(), "up to 3 records") || len(mutations(server.Requests())) != before {
		t.Fatal("owners were not counted against the record limit", err)
	}
}

func TestNotesDeleteUnlinkStopsAtUnplannedChanges(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"owner edited mid batch", "extra effect", "owner changed beyond the note", "lost response"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			server, base := recordServer(t)
			seedUnlinkNotes(t, server)
			args := []string{"notes", "delete", "N1", "N2", "--unlink"}
			preview := executeImport(t, base, append(args, "--dry-run")...)
			deletes := 0
			server.Override("DELETE /api/notes/{handle}", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				deletes++
				recorder := httptest.NewRecorder()
				next(recorder, r)
				var rows []resource.Object
				if err := jsoninput.Decode(recorder.Body.Bytes(), &rows); err != nil {
					t.Error(err)
				}
				switch mode {
				case "owner edited mid batch":
					event := server.Record(resource.Events, "e1")
					event["description"] = "edited elsewhere"
					server.Seed(t, "events", event)
				case "extra effect":
					note := server.Record(resource.Notes, "n4")
					rows = append(rows, grampsfake.Transaction(resource.Notes, note, note))
				case "owner changed beyond the note":
					rows[0].Obj("new")["description"] = "unexpected"
				case "lost response":
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				data, _ := json.Marshal(rows)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(data)
			})
			out, _, err := execute(t, "", append(base, append(args, "--expect", preview.Str("review_hash"))...)...)
			switch mode {
			case "lost response":
				if err != nil || server.Record(resource.Notes, "n2") != nil || !strings.Contains(out, `"outcome":"deleted"`) {
					t.Fatal("lost responses were not resolved from the owners", out, err)
				}
			case "owner edited mid batch":
				if err == nil || deletes != 1 || server.Record(resource.Notes, "n2") == nil || !strings.Contains(err.Error(), "not sent") {
					t.Fatal("an owner edited during the batch did not stop it", deletes, err)
				}
			default:
				if err == nil || deletes != 1 || !strings.Contains(err.Error(), "was committed") {
					t.Fatal("unplanned effects were trusted", deletes, out, err)
				}
			}
		})
	}
}

func TestNotesDeleteFindingsRecheckImportDates(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	date := func(year int) string {
		return `{"_class":"Date","calendar":0,"modifier":0,"quality":0,"dateval":[21,8,` + strconv.Itoa(year) + `,false],"newyear":0,"sortval":0,"text":""}`
	}
	for _, id := range []string{"1", "2", "3"} {
		fake.SeedJSON(t, "notes", `{"handle":"n`+id+`","gramps_id":"N`+id+`","type":"Source text","text":{"string":"Original date: 21 AUG 1862","tags":[]}}`)
	}
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Death","date":`+date(1862)+`,"note_list":["n1"]}`)
	fake.SeedJSON(t, "events", `{"handle":"e2","gramps_id":"E2","type":"Death","date":`+date(1863)+`,"note_list":["n2"]}`)
	fake.SeedJSON(t, "citations", `{"handle":"c3","gramps_id":"C3","date":`+date(1862)+`,"note_list":["n3"]}`)
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "note:N1", "--subject", "note:N2", "--subject", "note:N3", "--rule", "note-import-date")...)
	if err != nil {
		t.Fatal(out, err)
	}
	file := filepath.Join(t.TempDir(), "audit.json")
	if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	var audit resource.Object
	if err := jsoninput.Decode([]byte(out), &audit); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, finding := range resource.List(audit["records"]) {
		ids[resource.List(finding["records"])[0].Str("gramps_id")] = finding.Str("id")
	}
	preview := executeImport(t, base, "notes", "delete", "--findings", "@"+file, "--dry-run")
	if preview.Str("count") != "2" || preview.Str("record_changes") != "4" || bytes.Contains(mustJSON(t, preview), []byte(`"N2"`)) {
		t.Fatal("findings did not select only notes repeating their owners' dates", preview)
	}
	if _, _, err := execute(t, "", append(base, "notes", "delete", "--findings", "@"+file, "--finding", ids["N2"], "--dry-run")...); err == nil || !strings.Contains(err.Error(), "only repeats") {
		t.Fatal("a differing import date was selectable", err)
	}
	if _, _, err := execute(t, "", append(base, "notes", "delete", "N1", "--findings", "@"+file, "--dry-run")...); err == nil {
		t.Fatal("IDs and findings were combined")
	}
	citation := fake.Record(resource.Citations, "c3")
	citation["date"].(map[string]any)["dateval"] = []any{json.Number("22"), json.Number("8"), json.Number("1862"), false}
	fake.Seed(t, "citations", citation)
	if _, _, err := execute(t, "", append(base, "notes", "delete", "--findings", "@"+file, "--dry-run")...); err == nil || !strings.Contains(err.Error(), "differs_from_owner_date") {
		t.Fatal("a stale finding was deleted", err)
	}
	args := []string{"notes", "delete", "--findings", "@" + file, "--finding", ids["N1"]}
	out, _, err = execute(t, "", append(base, confirmedArgs(t, base, args...)...)...)
	if err != nil || fake.Record(resource.Notes, "n1") != nil || len(resource.List(fake.Record(resource.Events, "e1")["note_list"])) != 0 {
		t.Fatal("reviewed import date was not deleted with its link", out, err)
	}
}

// lockWaitNotice signals once the command reports that it waits for the write
// lock.
type lockWaitNotice struct {
	once    sync.Once
	waiting chan<- struct{}
}

func (n *lockWaitNotice) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("Waiting for another grmps write")) {
		n.once.Do(func() { n.waiting <- struct{}{} })
	}
	return len(p), nil
}

// TestNotesDeleteFindingsRechecksUnderTheWriteLock checks that the fresh audit
// runs once the deletion holds the write lock: an owner's date changed by the
// local writer the deletion waits for makes it refuse the finding.
func TestNotesDeleteFindingsRechecksUnderTheWriteLock(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "notes", `{"handle":"n1","gramps_id":"N1","type":"Source text","text":{"string":"Original date: 21 AUG 1862","tags":[]}}`)
	fake.SeedJSON(t, "events", `{"handle":"e1","gramps_id":"E1","type":"Death","date":{"_class":"Date","calendar":0,"modifier":0,"quality":0,"dateval":[21,8,1862,false],"newyear":0,"sortval":0,"text":""},"note_list":["n1"]}`)
	out, _, err := execute(t, "", append(base, "audit", "run", "--subject", "note:N1", "--rule", "note-import-date")...)
	if err != nil {
		t.Fatal(out, err)
	}
	file := filepath.Join(t.TempDir(), "audit.json")
	if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append(slices.Clone(base), append(confirmedArgs(t, base, "notes", "delete", "--findings", "@"+file), "--lock-timeout", "1m")...)
	release, err := lock.Write(t.Context(), testSharedWriteLockPath(t), lock.Owner{}, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	waiting, done, env := make(chan struct{}, 1), make(chan error, 1), environment(t)
	go func() {
		done <- Run(t.Context(), "test", args, Streams{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &lockWaitNotice{waiting: waiting}}, env)
	}()
	select {
	case <-waiting:
	case err := <-done:
		t.Fatal("deletion did not wait for the write lock", err)
	}
	event := fake.Record(resource.Events, "e1")
	event["date"].(map[string]any)["dateval"] = []any{json.Number("22"), json.Number("8"), json.Number("1862"), false}
	fake.Seed(t, "events", event)
	release()
	err = <-done
	var domain *fault.Error
	if !errors.As(err, &domain) || domain.Code != fault.StaleReviewCode || !strings.Contains(err.Error(), "differs_from_owner_date") || len(mutations(fake.Requests())) != 0 {
		t.Fatal("the finding was not rechecked under the write lock", err)
	}
}
