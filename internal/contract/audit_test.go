package contract_test

import (
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeEvidenceAuditScopesAndReadOnlyContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Anne", "--surname", "Example")
	source := s.written(t, "", "sources", "create", "--title", "Synthetic parish register", "--author", "Parish", "--publication", "Volume one")
	first := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "p. 12, entry 8", "--to", "person:"+person.Str("handle"))
	s.command(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "p. 12, entry 8", "--to", "person:"+person.Str("handle"))
	s.command(t, "", "events", "create", "--type", "Birth", "--date", "1900-01-02", "--to", "person:"+person.Str("handle"), "--primary", "birth")
	text := "The inspected marriage entry identifies Anne as Robert's wife and names both parents. The exact birthday remains unproved."
	s.command(t, "", "notes", "create", "--type", "Research", "--text", text, "--to", "person:"+person.Str("handle"))
	s.command(t, "", "notes", "create", "--type", "Research", "--text", "Note:\n"+strings.ReplaceAll(text, "'", "&apos;"), "--to", "person:"+person.Str("handle"))
	before, err := resource.FingerprintTree(t.Context(), s.client)
	if err != nil {
		t.Fatal(err)
	}
	profile := s.command(t, "", "audit", "run", "--subject", "person:"+person.Str("handle"))
	counts := profile.Obj("rule_counts")
	if profile["complete"] != true || profile["scope_complete"] != true || counts.Str("event-uncited") != "1" || counts.Str("note-duplicate") != "1" || counts.Str("citation-duplicate") != "1" {
		t.Fatal("native profile audit missed records or duplicate context", profile)
	}
	collection := s.command(t, "", "audit", "run", "--source", source.Str("handle"), "--rule", "citation-duplicate")
	if collection.Str("total") != "1" || collection.Obj("inspected").Str("citations") != "2" || collection.Obj("inspected").Str("people") != "" {
		t.Fatal("source backlink scope was incorrect", collection)
	}
	whole := s.command(t, "", "audit", "run", "--all", "--rule", "event-uncited")
	if whole.Str("total") != "1" || whole.Obj("scope")["all"] != true {
		t.Fatal(whole)
	}
	after, err := resource.FingerprintTree(t.Context(), s.client)
	if err != nil || before.SHA256 != after.SHA256 || before.Transaction != after.Transaction {
		t.Fatal("native audit mutated the tree", before, after, err)
	}
	if s.stored(t, resource.Citations, first.Str("handle")).Str("page") != "p. 12, entry 8" {
		t.Fatal("citation evidence changed")
	}
}
