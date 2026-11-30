package cli

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
)

func TestFamilyParentLimitsCountNativeMemberChanges(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, cap string
		reject    bool
	}{
		{"one", "1", true}, {"two", "2", true},
		{"exact", "3", false}, {"unbounded", "0", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, base := recordServer(t)
			server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","mother_handle":"p1","child_ref_list":[]}`)
			server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","family_list":["f1"]}`)
			server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","family_list":[]}`)
			args := append(slices.Clone(base), "families", "set-parent", "F1", "--mother", "I2", "--max-record-changes", test.cap)
			out, _, err := execute(t, "", append(slices.Clone(args), "--dry-run")...)
			if err != nil || len(mutations(server.Requests())) != 0 || !strings.Contains(out, `"dry_run":true`) {
				t.Fatal("a bounded dry run failed or wrote", out, err)
			}
			out, _, err = execute(t, "", args...)
			writes := len(mutations(server.Requests()))
			if test.reject {
				if err == nil || writes != 0 || !strings.Contains(err.Error(), "up to 3 records") {
					t.Fatal("oversized family edit was not refused before dispatch", out, err, writes)
				}
				return
			}
			var result resource.Object
			if err != nil || writes != 1 || jsoninput.Decode([]byte(out), &result) != nil || len(resource.List(result["affected"])) != 3 {
				t.Fatal("allowed family edit did not report its three native changes", out, err, writes)
			}
		})
	}
}

func TestFamilyCreateLimitsCountDistinctMembers(t *testing.T) {
	t.Parallel()
	for _, cap := range []string{"3", "4"} {
		t.Run(cap, func(t *testing.T) {
			server, base := recordServer(t)
			for _, person := range []string{
				`{"handle":"p1","gramps_id":"I1","family_list":[]}`,
				`{"handle":"p2","gramps_id":"I2","family_list":[]}`,
				`{"handle":"p3","gramps_id":"I3","parent_family_list":[]}`,
			} {
				server.SeedJSON(t, "people", person)
			}
			args := append(slices.Clone(base), "families", "create", "--father", "I1", "--mother", "I2", "--child", "I3", "--child", "p3", "--max-record-changes", cap)
			out, _, err := execute(t, "", args...)
			writes := len(mutations(server.Requests()))
			if cap == "3" {
				if err == nil || writes != 0 || !strings.Contains(err.Error(), "up to 4 records") {
					t.Fatal("family creation ignored native member changes", out, err, writes)
				}
				return
			}
			var result resource.Object
			if err != nil || writes != 1 || jsoninput.Decode([]byte(out), &result) != nil || len(resource.List(result["affected"])) != 4 {
				t.Fatal("family creation double-counted an ID/handle alias or omitted a member", out, err, writes)
			}
		})
	}
}

func TestFamilyChildLimitsDistinguishMembershipFromEvidence(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		args     []string
		existing bool
		changes  int
	}{
		{"add", []string{"add-child", "F1", "I1"}, false, 2},
		{"remove", []string{"remove-child", "F1", "I1"}, true, 2},
		{"replace person", []string{"replace-child", "F1", "I1", "--input", `{"ref":"I2"}`}, true, 3},
		{"replace relationship", []string{"replace-child", "F1", "I1", "--input", `{"mrel":"Adopted"}`}, true, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, reject := range []bool{true, false} {
				if reject && test.changes == 1 {
					continue // Zero means unbounded, so there is no smaller positive cap.
				}
				server, base := recordServer(t)
				children, membership := `[]`, `[]`
				if test.existing {
					children, membership = `[{"ref":"p1","frel":"Birth","mrel":"Birth"}]`, `["f1"]`
				}
				server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","child_ref_list":`+children+`}`)
				server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","parent_family_list":`+membership+`}`)
				server.SeedJSON(t, "people", `{"handle":"p2","gramps_id":"I2","parent_family_list":[]}`)
				cap := test.changes
				if reject {
					cap--
				}
				args := append(slices.Clone(base), "families")
				args = append(args, test.args...)
				args = append(args, "--max-record-changes", strconv.Itoa(cap))
				out, _, err := execute(t, "", args...)
				writes := len(mutations(server.Requests()))
				if reject {
					if err == nil || writes != 0 || !strings.Contains(err.Error(), "--max-record-changes") {
						t.Fatal("child edit exceeded its cap", out, err, writes)
					}
				} else if err != nil || writes != 1 {
					t.Fatal("child edit was refused within its native change count", out, err, writes)
				}
			}
		})
	}
}

func TestFamilyLimitsPreserveNoopAndReciprocalRepair(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, membership string
		writes           int
	}{
		{"noop", `["f1"]`, 0}, {"repair", `[]`, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, base := recordServer(t)
			server.SeedJSON(t, "families", `{"handle":"f1","gramps_id":"F1","mother_handle":"p1","child_ref_list":[]}`)
			server.SeedJSON(t, "people", `{"handle":"p1","gramps_id":"I1","family_list":`+test.membership+`}`)
			out, _, err := execute(t, "", append(slices.Clone(base), "families", "set-parent", "F1", "--mother", "I1", "--max-record-changes", "1")...)
			if err != nil || len(mutations(server.Requests())) != test.writes {
				t.Fatal("noop/repair behavior changed", out, err)
			}
		})
	}
}
