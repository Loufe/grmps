package planmodel

import (
	"errors"
	"fmt"
	"reflect"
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

func TestMergeReviewRequiresExactDiscardsAndBoundedChanges(t *testing.T) {
	review := MergePlan{Type: resource.People, Survivor: resource.Object{"handle": "s"}, Other: resource.Object{"handle": "o"}, Discarded: []string{"nickname"}, Incoming: []MergeIncoming{
		{Type: resource.People, Record: resource.Object{"handle": "s"}},
		{Type: resource.People, Record: resource.Object{"handle": "o"}},
		{Type: resource.Families, Record: resource.Object{"handle": "s"}},
		{Type: resource.People, Record: resource.Object{"handle": "child"}},
	}}
	if MergeRecordChanges(review) != 4 {
		t.Fatal("merge must count the survivor, the removed record and redirected records", MergeRecordChanges(review))
	}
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
	saved := SavedMerge{SurvivorID: "I1", OtherID: "I2", Accepted: []string{"nickname"}, RecordChanges: 4}
	if err := saved.Reviewed(review); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*MergePlan){
		"blocked": func(p *MergePlan) { p.Blockers = []string{"private record"} },
		"more changes": func(p *MergePlan) {
			p.Incoming = append(p.Incoming, MergeIncoming{Type: resource.Events, Record: resource.Object{"handle": "e"}})
		},
		"new discard": func(p *MergePlan) { p.Discarded = append(p.Discarded, "title") },
	} {
		fresh := review
		fresh.Incoming, fresh.Discarded = append([]MergeIncoming{}, review.Incoming...), append([]string{}, review.Discarded...)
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
