package cli

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write"
)

func TestWriteOutcomeDistinguishesChangeFromNoOp(t *testing.T) {
	t.Parallel()
	server, base := recordServer(t)
	server.SeedJSON(t, "sources", `{"handle":"s1","gramps_id":"S1","title":"Old","future":"preserved"}`)
	for _, tc := range []struct {
		args    []string
		outcome string
		changed int
	}{
		{[]string{"sources", "create", "--set", "title=Register"}, "created", 1},
		{[]string{"sources", "edit", "S1", "--set", "title=New"}, "updated", 1},
		{[]string{"sources", "edit", "S1", "--set", "title=New"}, "unchanged", 0},
		{[]string{"sources", "delete", "S1"}, "deleted", 1},
	} {
		if tc.outcome == "deleted" {
			tc.args = confirmedArgs(t, base, tc.args...)
		}
		start := len(server.Requests())
		out, _, err := execute(t, "", append(base, tc.args...)...)
		var result resource.Object
		if err != nil || jsoninput.Decode([]byte(out), &result) != nil {
			t.Fatalf("%v: %s, %v", tc.args, out, err)
		}
		affected := resource.List(result["affected"])
		if result.Str("outcome") != tc.outcome || result["verified"] != true || len(affected) != tc.changed || len(mutations(server.Requests()[start:])) != tc.changed {
			t.Fatalf("result disagrees with actual writes: %s", out)
		}
		for _, record := range affected {
			if record.Str("type") != "source" || record.Str("handle") == "" || record.Str("gramps_id") == "" || record["verified"] != true || record.Str("outcome") != tc.outcome {
				t.Fatalf("incomplete affected record: %v", record)
			}
		}
		if _, exists := result["updated"]; exists {
			t.Fatal("obsolete write booleans survived", result)
		}
	}
}

func TestWriteFailureKeepsConfirmedAndUncertainRecordsAndStops(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server, base := recordServer(t)
			for _, id := range []string{"1", "2", "3"} {
				server.Seed(t, "people", resource.Object{"handle": "p" + id, "gramps_id": "I" + id, "note_list": []any{}})
			}
			var committed atomic.Bool
			server.Override("/", func(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
				if r.Method == "PUT" && r.URL.Path == "/api/people/p2" {
					if code == http.StatusInternalServerError {
						next(httptest.NewRecorder(), r)
						committed.Store(true)
					}
					http.Error(w, "failed", code)
					return
				}
				if committed.Load() && r.URL.Path == "/api/people/p2" {
					// Resolving the lost response cannot read the record either.
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				next(w, r)
			})
			base[1] = server.URL
			// A filtering request cannot hide the failure's recovery receipt.
			out, _, err := execute(t, "", append(base, "notes", "create", "--text", "Evidence", "--to", "person:I1", "--to", "person:I2", "--to", "person:I3", "--jq", ".handle")...)
			var result resource.Object
			var execution *write.OutcomeError
			var apiErr *gramps.APIError
			if err == nil || !errors.As(err, &execution) || !errors.As(err, &apiErr) || apiErr.StatusCode != code || jsoninput.Decode([]byte(out), &result) != nil {
				t.Fatalf("lost failure state or HTTP cause: %s, %v", out, err)
			}
			want, count := "partial", 2
			if code == http.StatusInternalServerError {
				want, count = "uncertain", 3
			}
			affected := resource.List(result["affected"])
			if result.Str("outcome") != want || result["verified"] != false || len(affected) != count || len(result["recovery"].([]any)) == 0 {
				t.Fatalf("incorrect recovery receipt: %s", out)
			}
			if affected[0].Str("outcome") != "created" || affected[1].Str("handle") != "p1" || affected[1]["verified"] != true {
				t.Fatal("confirmed writes lost", affected)
			}
			if count == 3 && (affected[2].Str("handle") != "p2" || affected[2].Str("outcome") != "uncertain" || affected[2]["verified"] != false) {
				t.Fatal("unverified commit claimed success", affected)
			}
			if len(server.Records(resource.Notes)) != 1 || len(resource.HandleValues(server.Record(resource.People, "p1"), "note_list")) != 1 || len(resource.HandleValues(server.Record(resource.People, "p3"), "note_list")) != 0 {
				t.Fatal("failure repeated creation or continued to the next subject")
			}
		})
	}
}

func TestTaskWriteOutcomeDoesNotReplaceResearchStatus(t *testing.T) {
	t.Parallel()
	_, base := recordServer(t)
	out, _, err := execute(t, "", append(base, "tasks", "create", "Find birth", "--text", "Search parish register")...)
	var task resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &task) != nil || task.Obj("result").Str("status") != "Open" || task.Str("outcome") != "created" || task["verified"] != true {
		t.Fatalf("task status or write state lost: %s, %v", out, err)
	}
	out, _, err = execute(t, "", append(base, "tasks", "edit", task.Obj("result").Str("gramps_id"), "--status", "Done")...)
	var updated resource.Object
	if err != nil || jsoninput.Decode([]byte(out), &updated) != nil || updated.Obj("result").Str("status") != "Done" || updated.Str("outcome") != "updated" {
		t.Fatalf("task result conflates statuses: %s, %v", out, err)
	}
}

func TestWriteHelpPointsToTheWritesTopic(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		args  []string
		write bool
	}{{[]string{"people", "edit"}, true}, {[]string{"tasks", "create"}, true}, {[]string{"users", "edit"}, true}, {[]string{"import", "file"}, true}, {[]string{"api"}, true}, {[]string{"people", "get"}, false}, {[]string{"reconcile", "prepare"}, false}} {
		out, _, err := execute(t, "", append(test.args, "--help")...)
		if err != nil || strings.HasSuffix(out, "\n\n"+writeHelpFooter+"\n") != test.write || strings.Count(out, writeHelpFooter) > 1 {
			t.Fatalf("%v help footer=%t, want %t: %s, %v", test.args, !test.write, test.write, out, err)
		}
	}
	out, _, err := execute(t, "", "help", "writes")
	if err != nil || out != writesTopic+"\n\n" {
		t.Fatalf("writes topic was not printed alone: %q, %v", out, err)
	}
}
