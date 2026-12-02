package planmodel

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

func errorCode(err error) fault.Code {
	var domain *fault.Error
	if errors.As(err, &domain) {
		return domain.Code
	}
	return ""
}

func TestFamilyMembershipTargetsListParentsThenChildrenOnce(t *testing.T) {
	before := resource.Object{"father_handle": "f", "mother_handle": "", "child_ref_list": []any{map[string]any{"ref": "c1"}, map[string]any{"ref": "c2"}}}
	after := resource.Object{"father_handle": "f", "mother_handle": "m", "child_ref_list": []any{map[string]any{"ref": "c2"}, map[string]any{"ref": "c3"}}}
	want := []FamilyPerson{
		{Handle: "f", List: "family_list", Present: true},
		{Handle: "m", List: "family_list", Present: true},
		{Handle: "c1", List: "parent_family_list", Present: false},
		{Handle: "c2", List: "parent_family_list", Present: true},
		{Handle: "c3", List: "parent_family_list", Present: true},
	}
	if got := FamilyMembershipTargets(before, after); !reflect.DeepEqual(got, want) {
		t.Fatalf("FamilyMembershipTargets = %+v", got)
	}
	if got := FamilyMembershipTargets(nil, resource.Object{}); len(got) != 0 {
		t.Fatal("empty family has membership targets", got)
	}
}

func TestTaskInputAttributesAndValidation(t *testing.T) {
	title, blank := "Visit archive", "  "
	subjects, badSubjects := []string{"person:I1"}, []string{"unknown:I1"}
	for _, test := range []struct {
		name  string
		input TaskInput
		want  []resource.Object
		err   string
	}{
		{"nothing", TaskInput{}, nil, "set --title"},
		{"blank title", TaskInput{Title: &blank}, nil, "title is empty"},
		{"blank text", TaskInput{Text: &blank}, nil, "description is empty"},
		{"status and priority", TaskInput{Status: "in progress", Priority: "HIGH"}, []resource.Object{taskAttribute("Status", "In Progress"), taskAttribute("Priority", "1")}, ""},
		{"unknown status", TaskInput{Status: "later"}, nil, "status must be one of Open, In Progress, Blocked, Done"},
		{"unknown priority", TaskInput{Priority: "urgent"}, nil, "priority must be"},
		{"title only", TaskInput{Title: &title}, []resource.Object{}, ""},
		{"subjects", TaskInput{Subjects: &subjects}, []resource.Object{}, ""},
		{"invalid subjects", TaskInput{Subjects: &badSubjects}, []resource.Object{}, "must be TYPE:ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.input.Validate()
			if test.err == "" && err != nil || test.err != "" && (err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(test.err))) {
				t.Fatalf("Validate() = %v, want %q", err, test.err)
			}
			if err != nil && errorCode(err) != fault.InvalidInputCode {
				t.Fatal("task validation is not an input error", err)
			}
			if attributes, err := test.input.Attributes(); test.want != nil && (err != nil || !reflect.DeepEqual(attributes, test.want)) {
				t.Fatalf("Attributes() = %v, %v", attributes, err)
			}
		})
	}
}

func TestMergeReviewRequiresExactDiscards(t *testing.T) {
	review := MergePlan{Type: resource.People, Survivor: resource.Object{"handle": "s"}, Other: resource.Object{"handle": "o"}, Discarded: []string{"nickname"}}
	for accepted, want := range map[string]string{"nickname": "", "": "would discard nonempty field nickname", "nickname,title": "--accept-discard title is not"} {
		err := review.ValidateDiscard(strings.FieldsFunc(accepted, func(r rune) bool { return r == ',' }))
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Fatalf("ValidateDiscard(%q) = %v", accepted, err)
		}
	}
	blocked := review
	blocked.Blockers = []string{"private record"}
	if err := blocked.ValidateDiscard([]string{"nickname"}); err == nil || !strings.Contains(err.Error(), "merge blocked") {
		t.Fatal("blocked merge validated", err)
	}
	saved := SavedMerge{SurvivorID: "I1", OtherID: "I2", Accepted: []string{"nickname"}, RecordChanges: 2}
	if err := saved.Reviewed(review); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*MergePlan){
		"blocked":     func(p *MergePlan) { p.Blockers = []string{"private record"} },
		"new discard": func(p *MergePlan) { p.Discarded = append(p.Discarded, "title") },
	} {
		fresh := review
		fresh.Discarded = append([]string{}, review.Discarded...)
		change(&fresh)
		if err := saved.Reviewed(fresh); errorCode(err) != fault.StaleReviewCode {
			t.Fatalf("%s: stale merge review accepted: %v", name, err)
		}
	}
}

func TestReviewHashesAreStableAndValidated(t *testing.T) {
	first, err := Hash(resource.Object{"b": 1, "a": "x"})
	if err != nil {
		t.Fatal(err)
	}
	second, _ := Hash(resource.Object{"a": "x", "b": 1})
	if first != second || len(first) != 64 {
		t.Fatal("review hash depends on key order", first, second)
	}
	if _, err := Hash(func() {}); err == nil {
		t.Fatal("unencodable review hashed")
	}
	for expect, valid := range map[string]bool{"": true, first: true, first[:63]: false, strings.Repeat("z", 64): false} {
		if err := ValidateReviewHash(expect); (err == nil) != valid {
			t.Fatalf("ValidateReviewHash(%q) = %v", expect, err)
		}
	}
	if ValidateExpectedReview("", true) != nil || ValidateExpectedReview("", false) == nil || ValidateExpectedReview(first, false) != nil {
		t.Fatal("apply without a review hash was not refused")
	}
}

func TestFailedOutcomeIsPartialOnlyAfterEstablishedChanges(t *testing.T) {
	updated := Single(Record{Type: "person", Handle: "h1", Outcome: "updated", Verified: true})
	cases := []struct {
		outcome    Outcome
		want       Status
		incomplete bool
	}{
		{Outcome{Outcome: "unchanged", Affected: []Record{}, Verified: true}, "unchanged", false},
		{updated, "partial", true},
		{Single(Record{Type: "tree", Handle: "t1", Outcome: "uncertain"}, "inspect"), "uncertain", true},
	}
	for _, c := range cases {
		failed := c.outcome.Failed()
		if failed.Outcome != c.want || failed.Verified || failed.Incomplete() != c.incomplete || !reflect.DeepEqual(failed.Affected, c.outcome.Affected) || !reflect.DeepEqual(failed.Recovery, c.outcome.Recovery) {
			t.Fatalf("%+v failed as %+v", c.outcome, failed)
		}
	}
	if updated.Outcome != "updated" || !updated.Verified || updated.Incomplete() {
		t.Fatalf("Failed changed its receiver or Single lost the record's state: %+v", updated)
	}
}

func TestMergeSummaryReportsSavedProgress(t *testing.T) {
	plan := Reconciliation{Merges: []SavedMerge{
		{Type: resource.People, SurvivorID: "I1", OtherID: "I2"},
		{Type: resource.Events, SurvivorID: "E1", OtherID: "E2", Pending: &MergePlan{}},
		{Type: resource.Notes, SurvivorID: "N1", OtherID: "N2"},
	}, MergesCompleted: 1}
	states := []string{}
	for _, merge := range plan.MergeSummary() {
		states = append(states, fmt.Sprintf("%d:%s:%s", merge.Merge, merge.Type, merge.State))
	}
	if strings.Join(states, " ") != "1:person:completed 2:event:dispatched 3:note:pending" || !plan.MergesStarted() {
		t.Fatal("merge progress", states)
	}
	if (Reconciliation{Merges: plan.Merges[2:]}).MergesStarted() {
		t.Fatal("undispatched merges reported as started")
	}
}

func TestParseKindAcceptsOnlyCanonicalSingularNames(t *testing.T) {
	for name, valid := range map[string]bool{"person": true, "media": true, "people": false, "Person": false, "": false} {
		kind, err := ParseKind(name)
		if (err == nil) != valid || Kind(name).Valid() != valid {
			t.Fatalf("ParseKind(%q) = %q, %v", name, kind, err)
		}
		if valid && kind.Type().Singular != name {
			t.Fatal("kind type", kind.Type())
		}
	}
}

// addCase is one Outcome.Add merge rule: the receiver and parts, and the merged outcome.
type addCase struct {
	name  string
	o     Outcome
	parts []Outcome
	want  Outcome
}

func addRecord(handle string, outcome Status, verified bool, changed ...string) Record {
	return Record{Type: "person", Handle: handle, Outcome: outcome, Verified: verified, Changed: changed}
}

// addUnchanged is a verified outcome that changed nothing, as Add returns it.
func addUnchanged() Outcome {
	return Outcome{Outcome: Unchanged, Affected: []Record{}, Verified: true}
}

// checkAdd runs each merge rule and checks that Add never writes into its inputs' lists.
func checkAdd(t *testing.T, cases []addCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := backing(c.o, c.parts)
			if got := c.o.Add(c.parts...); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			if after := backing(c.o, c.parts); !reflect.DeepEqual(after, before) {
				t.Fatalf("Add wrote into its inputs' lists: %v became %v", before, after)
			}
		})
	}
}

func TestOutcomeAddMergesRecords(t *testing.T) {
	spare := make([]string, 1, 4)
	spare[0] = "a"
	checkAdd(t, []addCase{
		{"no parts give an empty, not absent, affected list",
			Outcome{Outcome: Unchanged, Verified: true}, nil,
			addUnchanged()},
		{"no parts still merge the receiver's repeated records",
			Outcome{Outcome: Updated, Verified: true, Affected: []Record{addRecord("p1", Updated, true, "a"), addRecord("p1", Updated, true, "b")}}, nil,
			Outcome{Outcome: Updated, Verified: true, Affected: []Record{addRecord("p1", Updated, true, "a", "b")}}},
		{"a zero receiver is unverified, so an established change reads partial",
			Outcome{}, []Outcome{Single(addRecord("p1", Updated, true))},
			Outcome{Outcome: Partial, Affected: []Record{addRecord("p1", Updated, true)}}},
		{"records keep their first position and the type separates equal handles",
			addUnchanged(), []Outcome{Single(addRecord("p1", Updated, true)), Single(Record{Type: "family", Handle: "p1", Outcome: Updated, Verified: true}), Single(addRecord("p2", Updated, true)), Single(addRecord("p1", Updated, true))},
			Outcome{Outcome: Updated, Verified: true, Affected: []Record{addRecord("p1", Updated, true), {Type: "family", Handle: "p1", Outcome: Updated, Verified: true}, addRecord("p2", Updated, true)}}},
		{"an uncertain record stays uncertain after a verified update",
			addUnchanged(), []Outcome{Single(addRecord("p1", Uncertain, false)), Single(addRecord("p1", Updated, true))},
			Outcome{Outcome: Uncertain, Affected: []Record{addRecord("p1", Uncertain, false)}}},
		{"a later uncertain part makes the record uncertain",
			addUnchanged(), []Outcome{Single(addRecord("p1", Updated, true)), Single(addRecord("p1", Uncertain, false))},
			Outcome{Outcome: Uncertain, Affected: []Record{addRecord("p1", Uncertain, false)}}},
		{"a creation survives a later update",
			addUnchanged(), []Outcome{Single(addRecord("p1", Created, true)), Single(addRecord("p1", Updated, true))},
			Outcome{Outcome: Created, Verified: true, Affected: []Record{addRecord("p1", Created, true)}}},
		{"a later deletion replaces a creation on the record, not on the outcome",
			addUnchanged(), []Outcome{Single(addRecord("p1", Created, true)), Single(addRecord("p1", Deleted, true))},
			Outcome{Outcome: Created, Verified: true, Affected: []Record{addRecord("p1", Deleted, true)}}},
		{"a later unchanged part keeps the record's outcome",
			addUnchanged(), []Outcome{Single(addRecord("p1", Updated, true)), Single(addRecord("p1", Unchanged, true))},
			Outcome{Outcome: Updated, Verified: true, Affected: []Record{addRecord("p1", Updated, true)}}},
		{"a later change replaces an update",
			addUnchanged(), []Outcome{Single(addRecord("p1", Updated, true)), Single(addRecord("p1", Deleted, true))},
			Outcome{Outcome: Deleted, Verified: true, Affected: []Record{addRecord("p1", Deleted, true)}}},
		{"a record is verified only if every part verified it, and the outcome is then partial",
			addUnchanged(), []Outcome{Single(addRecord("p1", Updated, true)), Single(addRecord("p1", Updated, false))},
			Outcome{Outcome: Partial, Affected: []Record{addRecord("p1", Updated, false)}}},
		{"a later Gramps ID replaces an earlier one and an empty one keeps it",
			addUnchanged(), []Outcome{Single(Record{Type: "person", Handle: "p1", GrampsID: "I1", Outcome: Created, Verified: true}), Single(Record{Type: "person", Handle: "p1", GrampsID: "I2", Outcome: Updated, Verified: true}), Single(addRecord("p1", Updated, true))},
			Outcome{Outcome: Created, Verified: true, Affected: []Record{{Type: "person", Handle: "p1", GrampsID: "I2", Outcome: Created, Verified: true}}}},
		{"changed fields are listed once each in first-seen order",
			addUnchanged(), []Outcome{Single(addRecord("p1", Updated, true, spare...)), Single(addRecord("p1", Updated, true, "b", "a", "c"))},
			Outcome{Outcome: Updated, Verified: true, Affected: []Record{addRecord("p1", Updated, true, "a", "b", "c")}}},
		{"records without a handle are one uncertain creation per type",
			addUnchanged(), []Outcome{Single(Record{Type: "person", Outcome: Uncertain}), Single(Record{Type: "person", Outcome: Uncertain}), Single(Record{Type: "family", Outcome: Uncertain})},
			Outcome{Outcome: Uncertain, Affected: []Record{{Type: "person", Outcome: Uncertain}, {Type: "family", Outcome: Uncertain}}}},
	})
}

func TestOutcomeAddMergesOutcomes(t *testing.T) {
	yes, no := true, false
	spareRecovery := make([]string, 1, 4)
	spareRecovery[0] = "r0"
	checkAdd(t, []addCase{
		{"recovery steps follow the parts in order",
			Outcome{Outcome: Unchanged, Verified: true, Recovery: []string{"r0"}}, []Outcome{{Outcome: Unchanged, Verified: true, Recovery: []string{"r1"}}, {Outcome: Unchanged, Verified: true, Recovery: []string{"r2", "r3"}}},
			Outcome{Outcome: Unchanged, Verified: true, Affected: []Record{}, Recovery: []string{"r0", "r1", "r2", "r3"}}},
		{"recovery steps are a new list, never the receiver's spare room",
			Outcome{Outcome: Unchanged, Verified: true, Recovery: spareRecovery}, []Outcome{{Outcome: Unchanged, Verified: true, Recovery: []string{"r1"}}},
			Outcome{Outcome: Unchanged, Verified: true, Affected: []Record{}, Recovery: []string{"r0", "r1"}}},
		{"diff completeness stays unknown while no part reports it",
			addUnchanged(), []Outcome{addUnchanged()},
			addUnchanged()},
		{"the first reported diff completeness is adopted",
			addUnchanged(), []Outcome{{Outcome: Unchanged, Verified: true, DiffComplete: &yes}},
			Outcome{Outcome: Unchanged, Verified: true, Affected: []Record{}, DiffComplete: &yes}},
		{"an incomplete diff lowers a complete one and a later complete one does not raise it",
			Outcome{Outcome: Unchanged, Verified: true, DiffComplete: &yes}, []Outcome{{Outcome: Unchanged, Verified: true, DiffComplete: &no}, {Outcome: Unchanged, Verified: true, DiffComplete: &yes}, addUnchanged()},
			Outcome{Outcome: Unchanged, Verified: true, Affected: []Record{}, DiffComplete: &no}},
		{"an uncertain receiver stays uncertain after a verified creation",
			Single(addRecord("p1", Uncertain, false)), []Outcome{Single(addRecord("p2", Created, true))},
			Outcome{Outcome: Uncertain, Affected: []Record{addRecord("p1", Uncertain, false), addRecord("p2", Created, true)}}},
		{"a partial part makes a verified update partial",
			Single(addRecord("p1", Updated, true)), []Outcome{{Outcome: Partial, Verified: true}},
			Outcome{Outcome: Partial, Verified: true, Affected: []Record{addRecord("p1", Updated, true)}}},
		{"an unverified part with nothing affected leaves the outcome unverified, not partial",
			addUnchanged(), []Outcome{{Outcome: Unchanged, Affected: []Record{}}},
			Outcome{Outcome: Unchanged, Affected: []Record{}}},
		{"a creation outranks a later change of another record",
			addUnchanged(), []Outcome{Single(addRecord("p1", Created, true)), Single(addRecord("p2", Merged, true))},
			Outcome{Outcome: Created, Verified: true, Affected: []Record{addRecord("p1", Created, true), addRecord("p2", Merged, true)}}},
		{"a later change replaces an earlier one",
			Single(addRecord("p1", Updated, true)), []Outcome{Single(addRecord("p2", Merged, true))},
			Outcome{Outcome: Merged, Verified: true, Affected: []Record{addRecord("p1", Updated, true), addRecord("p2", Merged, true)}}},
		{"an unchanged part keeps the outcome",
			Single(addRecord("p1", Updated, true)), []Outcome{addUnchanged()},
			Outcome{Outcome: Updated, Verified: true, Affected: []Record{addRecord("p1", Updated, true)}}},
		{"a started job with nothing affected yet reports started",
			addUnchanged(), []Outcome{{Outcome: Started, Affected: []Record{}}},
			Outcome{Outcome: Started, Affected: []Record{}}},
	})
}

// backing copies every recovery and changed-field list's backing array, up to
// its capacity, so a test can tell when Add appends into an input's spare room.
func backing(o Outcome, parts []Outcome) [][]string {
	var lists [][]string
	for _, outcome := range append([]Outcome{o}, parts...) {
		lists = append(lists, slices.Clone(outcome.Recovery[:cap(outcome.Recovery)]))
		for _, r := range outcome.Affected {
			lists = append(lists, slices.Clone(r.Changed[:cap(r.Changed)]))
		}
	}
	return lists
}
