package cli

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/output"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

// commandText runs a command with text output, requires each fragment in its
// view and refuses what no text view prints: a quoted handle key, which means
// a JSON dump, and the section_status and date_native fields JSON adds.
func commandText(t *testing.T, base, args []string, fragments ...string) string {
	t.Helper()
	out, diagnostic, err := execute(t, "", append(append(slices.Clone(base), "--format", "text"), args...)...)
	if err != nil {
		t.Fatalf("%v: %v\n%s\n%s", args, err, diagnostic, out)
	}
	for _, fragment := range fragments {
		if !strings.Contains(out, fragment) {
			t.Errorf("%v: missing %q in\n%s", args, fragment, out)
		}
	}
	for _, native := range []string{`"handle"`, "section_status", "date_native"} {
		if strings.Contains(out, native) {
			t.Errorf("%v: native field or value %q in\n%s", args, native, out)
		}
	}
	return out
}

func TestRecordWriteTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person-handle","gramps_id":"I1","primary_name":{"first_name":"Alex"},"gender":3,"event_ref_list":[]}`)
	fake.SeedJSON(t, "notes", `{"handle":"private-note-handle","gramps_id":"N1","type":"Research","text":{"string":"A &amp; B","tags":[]}}`)
	fake.SeedJSON(t, "sources", `{"handle":"private-source-handle","gramps_id":"S1","title":"Register"}`)
	created := commandText(t, base, []string{"people", "create", "--given", "Kit", "--gender", "other"}, "outcome:", "created", "Kit", "Gender:", "other")
	if !strings.HasPrefix(created, "outcome:") {
		t.Errorf("write receipt did not lead with its outcome\n%s", created)
	}
	if title := executeImport(t, base, "sources", "create", "--title", "Copy register").Obj("result").Str("title"); title != "Copy register" {
		t.Errorf("JSON receipt does not hold the title its text prints: %q", title)
	}
	out := commandText(t, base, []string{"sources", "edit", "S1", "--title", "Revised register", "--dry-run"},
		"Planned steps (1)", "source S1", "Register → Revised register", "Apply:", "sources edit")
	if strings.Contains(out, "private-source-handle") || strings.Contains(out, "--dry-run") {
		t.Errorf("preview exposed a handle or kept its dry-run flag\n%s", out)
	}
	commandText(t, base, []string{"sources", "edit", "S1", "--title", "Revised register"}, "outcome:", "S1 Revised register")
	edited := commandText(t, base, []string{"people", "edit", "I1", "--given", "Alexis"}, "(Name › Given name)", "Name › Given name: Alex → Alexis", "Changed fields: Name › Given name")
	if strings.Contains(edited, "first_name") {
		t.Errorf("write text named a native field\n%s", edited)
	}
	if changed := executeImport(t, base, "people", "edit", "I1", "--given", "Alex").Obj("result")["changed"]; fmt.Sprint(changed) != "[primary_name.first_name]" {
		t.Errorf("JSON receipt does not keep the native field name: %v", changed)
	}
	commandText(t, base, []string{"notes", "normalize", "N1", "--decode-entities", "--dry-run"}, "Normalize notes", "Changes (1)", "N1", "&amp;")
	remove := []string{"sources", "delete", "S1"}
	commandText(t, base, append(slices.Clone(remove), "--dry-run"), "Delete source", "Records (1)", "Revised register")
	commandText(t, base, confirmedArgs(t, base, remove...), "deleted", "source S1", "Completed 1 of 1 steps")
}

func TestEventAndTaskWriteTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "events", `{"handle":"private-event-handle","gramps_id":"E1","type":"Census"}`)
	fake.SeedJSON(t, "people", `{"handle":"private-person-handle","gramps_id":"I1","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"private-event-handle","role":"Witness"}]}`)
	fake.SeedJSON(t, "people", `{"handle":"private-other-handle","gramps_id":"I2","birth_ref_index":-1,"death_ref_index":-1,"event_ref_list":[{"ref":"private-event-handle","role":"Witness"}]}`)
	out := commandText(t, base, []string{"events", "detach", "E1", "--from", "person:private-person-handle", "--role", "Witness"},
		"Unlink event E1", "Subjects (1)", "person:I1")
	if strings.Contains(out, "private-event-handle") || strings.Contains(out, "private-person-handle") {
		t.Errorf("event unlink leaked handles\n%s", out)
	}
	if id := executeImport(t, base, "events", "detach", "E1", "--from", "person:I2", "--role", "Witness").Obj("result").Str("event_id"); id != "E1" {
		t.Errorf("JSON unlink receipt does not name the event its text names: %q", id)
	}
	out = commandText(t, base, []string{"tasks", "create", "Compare registers", "--text", "Compare the source copies", "--subject", "person:private-person-handle"},
		"Compare registers", "Subjects (1)", "person:I1")
	if strings.Contains(out, "private-person-handle") {
		t.Errorf("task receipt exposed a handle\n%s", out)
	}
	receipt := executeImport(t, base, "tasks", "create", "Compare copies", "--text", "Compare the copies", "--subject", "person:private-person-handle")
	if subjects := receipt.Obj("result")["subjects"]; fmt.Sprint(subjects) != "[person:I1]" {
		t.Errorf("JSON receipt does not name the subject the text names: %v", subjects)
	}
}

func TestMergeTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	nativeMerges(t, fake, nil)
	args := []string{"citations", "merge", "C1", "C2"}
	if preview := executeImport(t, base, append(slices.Clone(args), "--dry-run")...); preview.Obj("survivor").Str("title") != "p. 12, entry 8" || preview.Obj("other").Str("title") != "p. 12, entry 8" {
		t.Errorf("JSON merge preview does not hold the titles its text prints: %v %v", preview["survivor"], preview["other"])
	}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "Merge citation", "Survivor:", "C1", "Merge into survivor:", "C2",
		"Incoming references (1)", "E2", "Carried to the survivor:", "N2", "Review hash:", "--expect")
	commandText(t, base, confirmedArgs(t, base, args...), "outcome:", "merged", "Survivor: citation C1", "p. 12, entry 8")
	if title := executeConfirmedImport(t, base, "citations", "merge", "C1", "C10").Obj("result").Str("title"); title != "p. 12, entry 8" {
		t.Errorf("JSON merge result does not hold the title its text prints: %q", title)
	}

	fake.SeedJSON(t, "tags", `{"handle":"private-tag-survivor","name":"Research"}`)
	fake.SeedJSON(t, "tags", `{"handle":"private-tag-removed","name":"research"}`)
	fake.SeedJSON(t, "sources", `{"handle":"tagged-source","gramps_id":"S2","title":"Archive","tag_list":["private-tag-removed"]}`)
	tags := []string{"tags", "merge", "name:Research", "name:research"}
	commandText(t, base, append(slices.Clone(tags), "--dry-run"), "Merge tags", "Research", "Records to retag (1)", "S2")
	commandText(t, base, confirmedArgs(t, base, tags...), "Completed 2 of 2 steps")
}

func TestDuplicateMergeTextView(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	seedDuplicateCitations(t, fake)
	commandText(t, base, []string{"citations", "merge-duplicates", "--group", "C2,C1,C10", "--dry-run"},
		"Merge duplicate citation records", "Groups (1)", "Survivor: C1", "Merge: C2", "Merge notes:", "Review hash:")
}

func TestMediaUploadTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person-handle","gramps_id":"I1","media_list":[]}`)
	file := filepath.Join(t.TempDir(), "scan.jpg")
	if err := os.WriteFile(file, []byte{0xff, 0xd8, 0xff, 0xe0, 0, 1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"media", "upload", file, "--title", "Register scan", "--to", "person:private-person-handle"}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "Upload media", "image/jpeg", "SHA256", "Planned steps", "Apply:")
	out := commandText(t, base, args, "outcome:", "Register scan", "File verified:", "Linked records (1)", "person:I1")
	if strings.Contains(out, "private-person-handle") {
		t.Errorf("media receipt exposed a handle\n%s", out)
	}
	replace := []string{"media", "replace", "O0001", file, "--missing"}
	commandText(t, base, append(slices.Clone(replace), "--dry-run"), "Replace media O0001 Register scan", "Original missing:", "Review hash:", "Apply:")
	if title := executeImport(t, base, append(slices.Clone(replace), "--dry-run")...).Str("title"); title != "Register scan" {
		t.Errorf("JSON replacement preview does not hold the title its text prints: %q", title)
	}
	commandText(t, base, replace, "outcome:", "unchanged", "media O0001 Register scan", "File verified:")
}

func TestReconcileTextViews(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	path := filepath.Join(t.TempDir(), "plan.json")
	input := `{"operations":[{"type":"source","key":"register","input":{"title":"Baptism register"}}]}`
	commandText(t, base, []string{"reconcile", "prepare", "--input", input, "--output", path},
		"Reconciliation plan", path, "Baptism register", "Planned steps (1)")
	commandText(t, base, []string{"reconcile", "status", path}, "Next phase:", "records", "Write lock held:")
	commandText(t, base, []string{"reconcile", "check", path}, "Ready:", "Record steps (1)", "source ready")
	commandText(t, base, []string{"reconcile", "apply", path, "--dry-run"}, "Create batches:", "Apply:", "grmps reconcile apply")
	commandText(t, base, []string{"reconcile", "apply", path}, "outcome:", "Records completed:", "Result identities (1)", "register: source")
}

func TestNativeImportTextViews(t *testing.T) {
	t.Parallel()
	base, _, file := nativeImportServer(t)
	args := []string{"tree", "restore", file, "--target-tree", "one"}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "restore one", "Records to", "Input SHA256", "Review hash:")
	review := executeImport(t, base, append(slices.Clone(args), "--dry-run")...)
	path := filepath.Join(t.TempDir(), "restore.json")
	verifyCommand := output.Command("receipt verify", nil, path)
	commandText(t, base, append(slices.Clone(args), "--expect", review.Str("review_hash"), "--receipt", path, "--wait=false"),
		"outcome:", "started", "restore one", "Receipt:", "Data verified:", verifyCommand)
	commandText(t, base, []string{"receipt", "show", path}, "restore one", "Receipt:", "Review hash:", "running", verifyCommand)
}

func TestUndoTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const transaction = `{"id":42,"description":"Update register","time":946684800,"connection":{"user":"Synthetic"},"undo":false,"changes":[]}`
	fake.Override("GET /api/transactions/history/42", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, transaction))
	})
	fake.Override("GET /api/transactions/history/42/undo", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"can_undo_without_force":false,"total_changes":1,"conflicts_count":1,"conflicts":[{"object_class":"Note","handle":"private-note-handle","conflict_type":"object_changed","description":"Native description mentions private-note-handle"}]}`))
	})
	fake.Override("POST /api/transactions/history/42/undo", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"task":{"id":"--undo;job"}}`))
	})
	out := commandText(t, base, []string{"history", "undo", "42", "--dry-run"}, "Undo transaction", "Update register", "Can undo without force:",
		"Conflicts (1)", "Note changed since this transaction", "Apply:", "grmps history undo 42")
	if strings.Contains(out, "private-note-handle") {
		t.Error("undo preview exposed a handle", out)
	}
	args := []string{"history", "undo", "42", "--wait=false"}
	const recovery = "Observe the job with grmps server-job wait -- '--undo;job' before repeating the undo"
	commandText(t, base, args, "outcome:", "started", "Undo transaction 42", recovery)
	jsonReceipt := executeImport(t, base, args...)
	if steps, _, _ := jsonReceipt.ArrayField("recovery"); !slices.Equal(steps, resource.StringArray([]string{recovery})) {
		t.Errorf("undo recovery JSON differs from its text: %v", jsonReceipt["recovery"])
	}
}

func TestDNAWriteTextView(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person-handle","gramps_id":"I1","primary_name":{"first_name":"Alex"},"event_ref_list":[]}`)
	fake.SeedJSON(t, "sources", `{"handle":"private-source-handle","gramps_id":"S1","title":"Synthetic results"}`)
	args := []string{"dna", "set-ydna", "I1", "--snps", "TEST1+", "--source", "S1", "--dry-run"}
	commandText(t, base, args, "Planned steps", "SNP results (1)", "TEST1+", "Review hash:", "Apply:")
	fake.Override("GET /api/people/private-person-handle/ydna", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"clade_lineage":[{"name":"TEST-1"}],"tree_version":"Synthetic release"}`))
	})
	commandText(t, base, args[:len(args)-1], "outcome:", "I1 Alex", "SNP results (1)", "Haplogroup lineage (1)", "TEST-1")
}

func TestBookmarkWriteTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person-handle","gramps_id":"I1","primary_name":{"first_name":"Alice"}}`)
	args := []string{"bookmarks", "add", "person", "I1"}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "I1", "Bookmark action:", "Bookmarks before:", "Apply:")
	out := commandText(t, base, args, "outcome:", "Bookmarks people I1", "Bookmarks after:")
	if strings.Contains(out, "private-person-handle") {
		t.Error("text exposed bookmark handles", out)
	}
	if id := executeConfirmedImport(t, base, "bookmarks", "delete", "person", "I1").Obj("result").Str("gramps_id"); id != "I1" {
		t.Errorf("JSON bookmark receipt does not name the record its text names: %q", id)
	}
	fake.SeedJSON(t, "people", `{"handle":"private-other-handle","gramps_id":"I2","primary_name":{"first_name":"Kelly"}}`)
	file := filepath.Join(t.TempDir(), "bookmarks.json")
	if err := os.WriteFile(file, []byte(`{"fake-tree":{"people":["private-person-handle","private-other-handle"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	importArgs := []string{"bookmarks", "import", file, "--tree", "fake-tree"}
	commandText(t, base, append(slices.Clone(importArgs), "--dry-run"), "Import bookmarks fake-tree", "Additions:", "Namespaces (1)", "people")
	commandText(t, base, confirmedArgs(t, base, importArgs...), "Imported bookmarks fake-tree", "Namespaces (1)", "Added")
}

func TestSavedFilterWriteTextViews(t *testing.T) {
	t.Parallel()
	_, base := newSavedFilterServer(t)
	rules := `{"rules":[{"name":"MatchIdOf","values":["I1"]}]}`
	args := []string{"filters", "create", "people", "Research", "--filter-rules", rules}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "Saved filter: people Research", "Can apply:", "Review hash:", "--expect")
	commandText(t, base, confirmedArgs(t, base, args...), "outcome:", "created", "Saved filter: people Research")
}

func TestMaintenanceTextViews(t *testing.T) {
	t.Parallel()
	base, state, _, _, _ := maintenanceServer(t)
	commandText(t, base, []string{"tree", "pending", "status"}, "No pending tree operation")
	args := []string{"tree", "repair", "--wait=false"}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "repair one Synthetic", "Review hash:", "Apply:")
	commandText(t, base, confirmedArgs(t, base, args...), "outcome:", "started", "repair one", "job-one")
	commandText(t, base, []string{"tree", "pending", "status"}, "repair one", "Recovery hash:", "Can release:", "job-one")
	*state = "SUCCESS"
	status := executeImport(t, base, "tree", "pending", "status")
	commandText(t, base, []string{"tree", "pending", "release", "--expect", status.Str("recovery_hash")}, "Released:", "true")
}

func TestResearcherWriteTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("GET /api/metadata/researcher/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Sam Example","email":"sam@example.invalid"}`))
	})
	fake.Override("PUT /api/metadata/researcher/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"Alex Example","email":"sam@example.invalid"}`))
	})
	args := []string{"researcher", "edit", "--input", `{"name":"Alex Example"}`}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "Researcher Alex Example", "Sam Example → Alex Example", "Review hash:", "Apply:")
	commandText(t, base, confirmedArgs(t, base, args...), "outcome:", "updated", "Researcher Alex Example")
}

func TestSurnameGroupWriteTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	var grouped atomic.Bool
	fake.Override("GET /api/name-groups/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		if !grouped.Load() {
			testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
		} else {
			testcheck.Check(t).Result(fmt.Fprint(w, `[{"surname":"Roe","group":"Rowe"}]`))
		}
	})
	fake.Override("GET /api/name-groups/Roe", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		group := "Roe"
		if grouped.Load() {
			group = "Rowe"
		}
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"surname":"Roe","group":%q}`, group))
	})
	fake.Override("POST /api/name-groups/Roe/Rowe", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		grouped.Store(true)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"surname":"Roe","group":"Rowe"}`))
	})
	args := []string{"names", "groups", "set", "Roe", "Rowe"}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "Surname group for Roe", "Previous group:", "Rowe", "Review hash:")
	commandText(t, base, args, "outcome:", "updated", "Surname group for Roe", "Previous group:", "Rowe")
}

func TestReconcilePrimaryRepairTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"private-person","gramps_id":"I1","birth_ref_index":0,"death_ref_index":-1,"event_ref_list":[{"ref":"private-old-birth","role":"Primary"}]}`)
	fake.SeedJSON(t, "events", `{"handle":"private-old-birth","gramps_id":"E1","type":"Birth"}`)
	fake.SeedJSON(t, "events", `{"handle":"private-new-birth","gramps_id":"E2","type":"Birth"}`)
	operations := []planmodel.Operation{{Type: "event", Ref: "E2", EventLinks: []planmodel.EventLinkInput{{To: "person:I1", Input: resource.Object{"role": "Primary"}, Primary: "birth"}}}}
	plan, err := reconcile.Prepare(t.Context(), fake.Writer().Client(), operations)
	if err != nil {
		t.Fatal(err)
	}
	after := plan.Steps[0].After
	after["event_ref_list"] = []any{map[string]any{"ref": "private-old-birth", "role": "Primary"}, map[string]any{"ref": "private-new-birth", "role": "Primary"}}
	after["birth_ref_index"] = 1
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := reconcile.Create(path, plan); err != nil {
		t.Fatal(err)
	}
	args := []string{"reconcile", "repair-primary", path, "--step", "1"}
	commandText(t, base, append(slices.Clone(args), "--dry-run"), "Repair primary events I1", path, "Birth event:", "E2", "Dry run", "Apply:")
	if preview := executeImport(t, base, append(slices.Clone(args), "--dry-run")...); preview.Obj("person").Str("gramps_id") != "I1" || preview.Obj("primary_events").Obj("birth").Str("gramps_id") != "E2" {
		t.Errorf("JSON repair preview does not name the person and event its text names: %v %v", preview["person"], preview["primary_events"])
	}
	out := commandText(t, base, args, "Repair primary events", "Saved plan updated:", "true")
	if strings.Contains(out, "Dry run") || strings.Contains(out, "private-new-birth") {
		t.Error("completed repair emitted dry-run text or a native handle", out)
	}
}

func TestCredentialWriteTextViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	const token = "synthetic-credential-secret"
	var calendarActive atomic.Bool
	fake.Override("GET /api/"+endpoint.CalendarTokenPath, func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"active":%t}`, calendarActive.Load()))
	})
	fake.Override("POST /api/"+endpoint.CalendarTokenPath, func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		calendarActive.Store(true)
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"active":true,"token":%q}`, token))
	})
	fake.Override("GET /api/"+endpoint.SyncTokenPath, func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprint(w, `[]`))
	})
	fake.Override("POST /api/"+endpoint.SyncTokenPath, func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"id":13,"label":"Test laptop","token":%q}`, token))
	})

	dir := t.TempDir()
	calendar := []string{"anniversaries", "token", "create", "--output", filepath.Join(dir, "calendar.json")}
	commandText(t, base, append(slices.Clone(calendar), "--dry-run"), "Calendar token create", "Active before:", "Active after:", "Review hash:")
	out := commandText(t, base, confirmedArgs(t, base, calendar...), "Calendar token", "Credential saved:", "Credential file:")
	if strings.Contains(out, token) {
		t.Error("calendar token leaked", out)
	}
	sync := []string{"auth", "sync-token", "create", "--label", "Test laptop", "--output", filepath.Join(dir, "sync.json")}
	commandText(t, base, append(slices.Clone(sync), "--dry-run"), "Sync token create Test laptop", "Review hash:", "Apply:")
	out = commandText(t, base, confirmedArgs(t, base, sync...), "Sync token create Test laptop", "Device ID:", "13", "Credential saved:")
	if strings.Contains(out, token) {
		t.Error("sync token leaked", out)
	}
}

func TestNoOpNativeImportTextView(t *testing.T) {
	t.Parallel()
	base, fixture, file := nativeImportServer(t)
	fixture.Mu.Lock()
	fixture.Restored = true
	fixture.Mu.Unlock()
	path := filepath.Join(t.TempDir(), "restore.json")
	args := []string{"tree", "restore", file, "--target-tree", "one", "--receipt", path}
	commandText(t, base, confirmedArgs(t, base, args...), "outcome:", "unchanged", "restore one", "No changes to dispatch")
}

func TestAdminWriteTextView(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	token := "header." + base64.RawURLEncoding.EncodeToString([]byte(`{"tree":"fake-tree","permissions":["ViewPrivate"]}`)) + ".signature"
	fake.AcceptTokens(token)
	setEnv(t, "GRAMPS_TOKEN", token)
	var edited atomic.Bool
	fake.Override("GET /api/users/alex/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		role := 1
		if edited.Load() {
			role = 3
		}
		testcheck.Check(t).Result(fmt.Fprintf(w, `{"name":"alex","full_name":"Alex Example","email":"alex@example.invalid","role":%d,"tree":"fake-tree"}`, role))
	})
	fake.Override("PUT /api/users/alex/", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		edited.Store(true)
		testcheck.Check(t).Result(fmt.Fprint(w, `{"name":"alex","role":3}`))
	})
	args := confirmedArgs(t, base, "users", "edit", "alex", "--role", "Editor")
	commandText(t, base, args, "outcome:", "updated", "user alex", "Full name:", "Alex Example", "Role:", "editor")
}

func TestMediaUploadRecoveryTextQuotesPath(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.Override("GET /api/media/media-1/file", func(w http.ResponseWriter, _ *http.Request, _ http.HandlerFunc) {
		http.Error(w, "synthetic original verification failure", http.StatusForbidden)
	})
	file := filepath.Join(t.TempDir(), "scan $(example).txt")
	if err := os.WriteFile(file, []byte("test scan data"), 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "", append(slices.Clone(base), "media", "upload", file, "--format", "text")...)
	want := "Resume with grmps media upload '" + file + "' --resume=media-1 and"
	if err == nil || !strings.Contains(out, want) {
		t.Fatalf("media upload lost its shell-quoted resume command: %v\n%s", err, out)
	}
}
