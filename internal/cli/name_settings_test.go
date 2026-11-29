package cli

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestNameSettingsPreserveEvidenceAndFenceChangedFormatCatalog(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Primary","display_as":0,"group_as":"Old","future":9223372036854775807,"citation_list":["c1"],"private":true},"alternate_names":[{"first_name":"Alternate","display_as":0,"future":{"keep":true},"note_list":["n1"]}],"event_ref_list":[],"birth_ref_index":-1,"death_ref_index":-1,"future":{"keep":true}}`)
	var catalog atomic.Value
	catalog.Store(`[{"number":-1,"name":"Custom","format":"%f","active":true,"future":9223372036854775807}]`)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		if strings.TrimSuffix(r.URL.Path, "/") == "/api/name-formats" {
			w.Header().Set("Content-Type", "application/json")
			testcheck.Check(t).Result(w.Write([]byte(catalog.Load().(string))))
			return
		}
		next(w, r)
	})
	base = append(base, "--url", fake.URL)
	out, _, err := execute(t, "", append(base, "names", "people", "edit", "I1", "--name", "0", "--format-number", "-1", "--group-as", "New", "--result", "record")...)
	if err != nil || !strings.Contains(out, `9223372036854775807`) || !strings.Contains(out, `"citation_list":["c1"]`) || !strings.Contains(out, `"note_list":["n1"]`) {
		t.Fatal("name evidence lost", out, err)
	}
	var stored resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &stored))
	if stored.Obj("primary_name").Str("group_as") != "Old" || resource.List(stored["alternate_names"])[0].Str("display_as") != "-1" {
		t.Fatal("wrong name selected", stored)
	}
	out, _, err = execute(t, "", append(base, "names", "people", "edit", "I1", "--format-number", "-1", "--dry-run")...)
	if err != nil {
		t.Fatal(err)
	}
	var preview resource.Object
	testcheck.Require(t).Error(jsoninput.Decode([]byte(out), &preview))
	commandText(t, base, []string{"names", "people", "edit", "I1", "--format-number", "-1", "--dry-run"},
		"person I1", "Name formats (", "Custom %f", "Default (server Gramps preferences) → Custom", "Review hash:")
	catalog.Store(`[{"number":-1,"name":"Custom","format":"%l","active":true,"future":9223372036854775807}]`)
	start := len(fake.Requests())
	_, _, err = execute(t, "", append(base, "names", "people", "edit", "I1", "--format-number", "-1", "--expect", preview.Str("review_hash"))...)
	if err == nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("changed native format catalog did not invalidate review", err)
	}
	_, _, err = execute(t, "", append(base, "names", "people", "edit", "I1", "--format-number", "3")...)
	if err == nil || len(mutations(fake.Requests()[start:])) != 0 {
		t.Fatal("inactive format fallback accepted", err)
	}
}

func TestNameEditSettingsRejectConflictsAndEmptyEdits(t *testing.T) {
	t.Parallel()
	for _, options := range []nameEditOptions{{}, {groupSet: true, clearGroup: true}} {
		if _, err := options.settings(); err == nil {
			t.Fatal("invalid name edit accepted", options)
		}
	}
	settings, err := (nameEditOptions{selector: "1", grouping: "Kept", groupSet: true, formatSet: true, number: -1}).settings()
	if err != nil || settings.Selector != "1" || *settings.Format != -1 || *settings.Group != "Kept" {
		t.Fatal("name edit settings", settings, err)
	}
	settings, err = (nameEditOptions{selector: "primary", grouping: "Ignored", clearGroup: true}).settings()
	if err != nil || settings.Format != nil || *settings.Group != "" {
		t.Fatal("cleared group", settings, err)
	}
}

func TestNameReadViews(t *testing.T) {
	t.Parallel()
	fake, base := recordServer(t)
	fake.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","primary_name":{"first_name":"Primary","display_as":0,"group_as":"Example"},"alternate_names":[{"first_name":"Alternate","display_as":-1,"group_as":"Sample"}]}`)
	fake.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
		var body string
		switch strings.TrimSuffix(r.URL.Path, "/") {
		case "/api/name-formats":
			body = `[{"number":-1,"name":"Custom","format":"%f","active":true,"future":9223372036854775807}]`
		case "/api/name-groups":
			body = `[{"surname":"Exampleton","group":"Example"}]`
		default:
			next(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		testcheck.Check(t).Result(w.Write([]byte(body)))
	})
	assertViewText(t, base, []string{"names", "formats", "list"}, []string{"Name formats (7)", "Custom", "Template", "%f", "Surname, Given Suffix"})
	assertViewText(t, base, []string{"names", "formats", "get", "--", "-1"}, []string{"-1 Custom", "Format:", "%f", "native tree catalog"})
	assertViewText(t, base, []string{"names", "groups", "list"}, []string{"Surname groups (1)", "Exampleton", "Example"})
	assertViewText(t, base, []string{"names", "people", "get", "I1"},
		[]string{"I1 Primary", "Names (2)", "Selector", "primary", "0 (default)", "Alternate", "-1", "Sample"})
	out, _, err := execute(t, "", append(base, "--format", "json", "names", "formats", "get", "--", "-1")...)
	const want = `{"active":true,"format":"%f","future":9223372036854775807,"name":"Custom","number":-1,"origin":"native tree catalog"}` + "\n"
	if err != nil || out != want {
		t.Fatalf("name-format JSON changed: got %q, want %q, error %v", out, want, err)
	}
}
