package audit

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

var (
	wholeYearAge   = regexp.MustCompile(`(?i)^\s*([0-9]+)(?:\s+years?)?\s*$`)
	vitalAgeClause = regexp.MustCompile(`(?i)(?:^|[;\n]|[.!?]\s+)\s*(?:aged|(?:reported )?age(?: at death| given as)?)(?:\s*:\s*|\s+)([0-9]+)(?:\s+years?)?(?:\s*[;\n]|\s*[,.!?](?:\s|$)|\s*$)`)
)

func checkEventAgeConflict(r *auditReporter, person resource.Object, add findingAdder) error {
	refs, _, err := person.ObjectsField("event_ref_list")
	if err != nil {
		return err
	}
	index, err := strconv.Atoi(person.Str("birth_ref_index"))
	if err != nil || index < 0 || index >= len(refs) || resource.PrimaryEventAt(person, index) != "birth" {
		return nil
	}
	birthRef := refs[index]
	birth := r.data.records[auditKey(resource.Events, birthRef.Str("ref"))]
	if birthRef.Str("role") != "Primary" || birth.Record.Str("type") != resource.VitalEventType("birth") {
		return nil
	}
	owner := resource.RecordSnapshot{Type: resource.People, Record: person}
	for i, ref := range refs {
		if ref.Str("ref") == birthRef.Str("ref") {
			continue
		}
		event := r.data.records[auditKey(resource.Events, ref.Str("ref"))]
		if err := compareEventAges(owner, birth, event, ref, i, add); err != nil {
			return err
		}
	}
	return nil
}

func compareEventAges(owner, birth, event resource.RecordSnapshot, ref resource.Object, index int, add findingAdder) error {
	ages := reportedEventAges(ref)
	basis := "Age attribute on the person's event reference"
	if len(ages) == 0 && resource.AttributeValue(ref, "Age") == "" {
		ages = describedVitalAge(ref, event.Record)
		basis = "Age statement in the death or burial description"
	}
	if len(ages) == 0 {
		return nil
	}
	birthDate, eventDate := birth.Record.Obj("date"), event.Record.Obj("date")
	minimum, maximum, known := dates.CompletedAgeRange(birthDate, eventDate)
	if !known {
		return nil
	}
	for _, age := range ages {
		if age >= minimum && age <= maximum {
			continue
		}
		details := resource.Object{
			"reported_age": age, "minimum_age": minimum, "maximum_age": maximum,
			"birth_date": dates.DateText(birthDate), "event_date": dates.DateText(eventDate), "basis": basis,
		}
		if err := add(fmt.Sprintf("event_ref_list[%d]", index), details, owner, birth, event); err != nil {
			return err
		}
	}
	return nil
}

func reportedEventAges(ref resource.Object) []int {
	var ages []int
	seen := map[int]bool{}
	for _, attr := range resource.List(ref["attribute_list"]) {
		if resource.AttributeType(attr) != "Age" {
			continue
		}
		match := wholeYearAge.FindStringSubmatch(attr.Str("value"))
		if match == nil {
			continue
		}
		age, err := strconv.Atoi(match[1])
		if err == nil && !seen[age] {
			seen[age] = true
			ages = append(ages, age)
		}
	}
	return ages
}

// A separately stated age in a death or burial summary usually refers to its
// subject. Leave narrative mentions and competing readings for human review.
func describedVitalAge(ref, event resource.Object) []int {
	kind := event.Str("type")
	if ref.Str("role") != "Primary" || kind != "Death" && kind != "Burial" {
		return nil
	}
	// The separator belongs to the following clause. Keep it available when
	// looking for a second match, including adjacent clauses.
	text := event.Str("description")
	match := vitalAgeClause.FindStringSubmatchIndex(text)
	if match == nil || vitalAgeClause.MatchString(text[match[3]:]) {
		return nil
	}
	age, err := strconv.Atoi(text[match[2]:match[3]])
	if err != nil {
		return nil
	}
	return []int{age}
}
