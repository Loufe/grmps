package contract_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/job"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
	"github.com/Loufe/grmps/internal/write/native"
)

func TestNativeUndoJobResponseContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Original", "--surname", "Retained")
	handle := person.Str("handle")
	before := s.stored(t, resource.People, handle)
	s.command(t, "", "people", "edit", handle, "--given", "Changed")
	history := s.command(t, "", "history", "list", "--page-size", "1")
	id := resource.List(history["records"])[0].Str("id")
	preview := s.command(t, "", "history", "undo", id, "--dry-run")
	if preview.Obj("check")["can_undo_without_force"] != true || s.stored(t, resource.People, handle).Obj("primary_name").Str("first_name") != "Changed" {
		t.Fatal("native undo preview changed data or lost conflicts", preview)
	}
	// A newer unrelated transaction does not conflict with the undo.
	s.command(t, "", "people", "create", "--given", "Unrelated")
	result := s.command(t, "", "history", "undo", id, "--result", "diff")
	if result.Obj("result")["undone"] != true || result["verified"] != true || result["diff_complete"] != true || result.Str("outcome") != "updated" || len(resource.List(result["diff"])) != 1 {
		t.Fatal("undo did not report the server's transaction", result)
	}
	after := s.stored(t, resource.People, handle)
	delete(before, "change")
	delete(after, "change")
	if !reflect.DeepEqual(before, after) {
		t.Fatal("native undo did not restore the complete original person", before, after)
	}
}

func TestNativeUndoReciprocalFamilyContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	father := s.written(t, "", "people", "create", "--given", "Father")
	child := s.written(t, "", "people", "create", "--given", "Child")
	fatherBefore, childBefore := s.stored(t, resource.People, father.Str("handle")), s.stored(t, resource.People, child.Str("handle"))
	family := s.written(t, "", "families", "create", "--father", father.Str("handle"), "--child", child.Str("handle"))
	history := s.command(t, "", "history", "list", "--page-size", "1")
	id := resource.List(history["records"])[0].Str("id")
	preview := s.command(t, "", "history", "undo", id, "--dry-run")
	if preview.Obj("check").Str("total_changes") != "3" {
		t.Fatal("preview omitted native reciprocal changes", preview)
	}
	// The stored transaction carries reference rows, class "7", which every
	// view leaves out (resource.RecordChanges).
	reference := func(change resource.Object) bool { return change.Str("obj_class") == "7" }
	stored, view := s.command(t, "", "history", "get", id, "--result", "record"), s.command(t, "", "history", "get", id)
	if !slices.ContainsFunc(resource.List(stored["changes"]), reference) || len(resource.List(view["changes"])) != 3 || slices.ContainsFunc(resource.List(preview.Obj("transaction")["changes"]), reference) {
		t.Fatal("history reference rows are gone from the stored transaction or shown in a view", stored, view, preview)
	}
	result := s.command(t, "", "history", "undo", id)
	if result["verified"] != true || len(resource.List(result["affected"])) != 3 {
		t.Fatal("undo omitted reciprocal changes", result)
	}
	for _, before := range []resource.Object{fatherBefore, childBefore} {
		after := s.stored(t, resource.People, before.Str("handle"))
		delete(before, "change")
		delete(after, "change")
		if !reflect.DeepEqual(before, after) {
			t.Fatal("native undo changed unrelated person data", before, after)
		}
	}
	if _, err := resource.Stored(t.Context(), s.client, resource.Families, family.Str("handle")); !resource.IsNotFound(err) {
		t.Fatal("native undo kept the family", err)
	}
}

func TestNativeUndoGuardAfterPreflightContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	note := s.written(t, "", "notes", "create", "--text", "Original")
	handle := note.Str("handle")
	s.command(t, "", "notes", "edit", handle, "--text", "Reviewed")
	history := s.command(t, "", "history", "list", "--page-size", "1")
	id := resource.List(history["records"])[0].Str("id")
	target, _ := url.Parse(s.base[1])
	reverse := httputil.NewSingleHostReverseProxy(target)
	var dispatches atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/api/transactions/history/"+id+"/undo" {
			if dispatches.Add(1) != 1 {
				t.Error("native undo replayed dispatch")
			}
			// Simulate a foreign writer after the CLI's final review, immediately
			// before the typed undo endpoint checks the selected history entry.
			before := s.stored(t, resource.Notes, handle)
			after, err := resource.Clone(before)
			if err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
			after.Obj("text")["string"] = "Foreign edit"
			if _, err := testWriteRuntime(t, s.writer).Execute(r.Context(), []write.Step{{Type: resource.Notes, Before: before, After: after}}); err != nil {
				t.Error(err)
				w.WriteHeader(500)
				return
			}
		}
		reverse.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	writer := s.connect(t, proxy.URL, 5*time.Second)
	runtime := testWriteRuntime(t, writer)
	options := native.UndoOptions{ID: id, Job: job.NativeOptions{Wait: true, MaxWait: 5 * time.Second, PollInterval: time.Millisecond}}
	result, err := native.Undo(t.Context(), runtime, options)
	if err == nil || result.Outcome.Verified || dispatches.Load() != 1 || s.stored(t, resource.Notes, handle).Obj("text").Str("string") != "Foreign edit" {
		t.Fatal("undo overwrote the foreign edit", result, err)
	}
	// --force is the server's override of its own conflict check.
	s.command(t, "", "history", "undo", id, "--force")
	if text := s.stored(t, resource.Notes, handle).Obj("text").Str("string"); text != "Original" {
		t.Fatal("forced undo did not restore the original", text)
	}
}

func TestNativeUndoAddDeleteContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	for _, action := range []string{"add", "delete"} {
		t.Run(action, func(t *testing.T) {
			note := s.written(t, "", "notes", "create", "--text", "Preserved native note")
			handle := note.Str("handle")
			before := s.stored(t, resource.Notes, handle)
			if action == "delete" {
				s.confirmed(t, "", "notes", "delete", handle)
			}
			history := s.command(t, "", "history", "list", "--page-size", "1")
			id := resource.List(history["records"])[0].Str("id")
			result := s.command(t, "", "history", "undo", id)
			if result.Obj("result")["undone"] != true || result["verified"] != true {
				t.Fatal("undo was not reported", result)
			}
			if action == "add" {
				_, err := resource.Stored(t.Context(), s.client, resource.Notes, handle)
				if !resource.IsNotFound(err) {
					t.Fatal("undo of native add did not delete note", err)
				}
			} else {
				after := s.stored(t, resource.Notes, handle)
				delete(before, "change")
				delete(after, "change")
				if !reflect.DeepEqual(before, after) {
					t.Fatal("undo of native delete changed note fields", before, after)
				}
			}
		})
	}
}
