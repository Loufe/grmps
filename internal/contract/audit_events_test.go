package contract_test

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestRepeatedEventAuditContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Subject")
	events := []resource.Object{}
	for range 2 {
		events = append(events, s.written(t, "", "events", "create", "--type", "Census", "--date", "1900", "--description", "Same entry", "--to", "person:"+person.Str("handle")))
	}
	result := s.command(t, "", "audit", "run", "--subject", "person:"+person.Str("handle"), "--rule", "event-duplicate")
	findings := resource.List(result["records"])
	if len(findings) != 1 || findings[0].Str("rule") != "event-duplicate" || result["scope_complete"] != true || len(resource.List(findings[0]["records"])) != 3 {
		t.Fatal("native repeated event candidate lost its profile scope", result)
	}
	// The suggested preview must be usable by the ordinary guarded merge
	// workflow, without changing records or assuming a confirmed survivor.
	previewArgs := findings[0].Obj("details")["merge_previews"].([]any)[0].([]any)
	args := []string{}
	for _, value := range previewArgs {
		args = append(args, value.(string))
	}
	s.command(t, "", args...)
	// Distinct claim qualifiers exclude a candidate on the next fresh audit.
	s.command(t, "", "events", "edit", events[1].Str("handle"), "--set", "description=Different entry")
	result = s.command(t, "", "audit", "run", "--subject", "person:"+person.Str("handle"), "--rule", "event-duplicate")
	if result.Str("count") != "0" {
		t.Fatal("different native claims were called repeated", result)
	}
}
