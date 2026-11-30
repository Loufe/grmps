package reconcile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/grampsxml"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/endpoint"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func importedEventBundle(t *testing.T, eventType, extra string) collection.Bundle {
	t.Helper()
	return importedEventBundleRole(t, eventType, "Primary", extra)
}
func importedEventBundleRole(t *testing.T, eventType, role, extra string) collection.Bundle {
	t.Helper()
	xml := `<database xmlns="http://gramps-project.org/xml/1.7.2/"><events><event handle="e" id="E1"><type>` + eventType + `</type><dateval val="1880"/></event></events><people><person handle="p" id="I1"><gender>U</gender><name><first>Alice</first><surname>Example</surname></name><eventref hlink="e" role="` + role + `" ` + extra + `/></person></people></database>`
	path := filepath.Join(t.TempDir(), "source.gramps")
	if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := grampsxml.Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:p"}, MaxPeople: 10})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func prepareImportedEvents(t *testing.T, fake *grampsfake.Server, b collection.Bundle) importplan.Prepared {
	t.Helper()
	server, tree, err := endpoint.Binding(t.Context(), fake.Client())
	if err != nil {
		t.Fatal(err)
	}
	m := importplan.Mapping{Version: 5, Server: server, Tree: tree, SourceSHA256: b.Origin.SHA256, BundleSHA256: testBundleHash(t, b)}
	for _, r := range b.Records {
		if r.Kind != "name" {
			m.Records = append(m.Records, importplan.Match{Source: r.Ref, Kind: planmodel.Kind(r.Kind), Action: importplan.ActionCreate})
		}
	}
	p, err := importplan.Prepare(t.Context(), fake.Client(), b, m, importplan.PrepareOptions{})
	if err != nil {
		t.Fatal(err, p.Issues)
	}
	if len(p.Issues) != 0 {
		t.Fatal("unexpected review issues", p.Issues)
	}
	return p
}
func TestImportedXMLImportKeepsPrivateParticipation(t *testing.T) {
	b := importedEventBundle(t, "Birth", `priv="1"`)
	fake := grampsfake.New(t)
	p := prepareImportedEvents(t, fake, b)
	plan, err := Prepare(t.Context(), fake.Client(), p.Operations)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, step := range plan.Steps {
		if step.Type == resource.People {
			found = true
			refs := resource.List(step.After["event_ref_list"])
			if len(refs) != 1 || refs[0]["private"] != true {
				t.Fatalf("private XML participation became public without any review issue: %v", refs)
			}
		}
	}
	if !found {
		t.Fatal("import did not plan the person", plan)
	}
}
func TestImportedXMLCustomLowercaseBirthIsNotVital(t *testing.T) {
	b := importedEventBundle(t, "birth", "")
	s, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	person, _ := s.Get("person:p")
	if v := s.Vitals(person)["birth"]; v != nil {
		t.Errorf("custom XML type birth is treated as builtin Birth: %v", v)
	}
	fake := grampsfake.New(t)
	p := prepareImportedEvents(t, fake, b)
	for _, op := range p.Operations {
		for _, link := range op.EventLinks {
			if link.Primary != "" {
				t.Errorf("custom XML type birth became builtin primary selection: %s", link.Primary)
			}
		}
	}
}

func TestImportedXMLCustomLowercaseRoleStaysCustom(t *testing.T) {
	b := importedEventBundleRole(t, "Birth", "primary", "")
	fake := grampsfake.New(t)
	p := prepareImportedEvents(t, fake, b)
	plan, err := Prepare(t.Context(), fake.Client(), p.Operations)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, step := range plan.Steps {
		if step.Type == resource.People {
			found = true
			refs := resource.List(step.After["event_ref_list"])
			if len(refs) != 1 || refs[0].Str("role") != "primary" {
				t.Fatalf("custom participation role was canonicalized into builtin Primary: %v", refs)
			}
		}
	}
	if !found {
		t.Fatal("import did not plan the person", plan)
	}
}

func TestOldComparisonBaselineRemainsReadableForRecovery(t *testing.T) {
	baseline := importedEventBundle(t, "Birth", "")
	baseline.Version = 1
	digest := testBundleHash(t, baseline)
	plan := planmodel.Reconciliation{Server: "https://gramps.example.invalid/api/", Tree: "tree", Steps: []planmodel.SavedStep{}, Results: map[string]planmodel.ResultReference{}, Guards: []resource.RecordSnapshot{}, Provenance: &planmodel.ImportProvenance{Format: baseline.Origin.Format, SHA256: baseline.Origin.SHA256, Baseline: &baseline, BaselineSHA256: digest}}
	path := filepath.Join(t.TempDir(), "recovery.json")
	if err := saveReconciliationPlan(t.Context(), path, plan, planFiles{}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(t.Context(), path)
	if err != nil {
		t.Fatal("old comparison semantics unnecessarily blocked execution recovery", err)
	}
	if loaded.Provenance.Baseline.Version != 1 || loaded.Provenance.BaselineSHA256 != digest {
		t.Fatal("old baseline was rewritten during recovery", loaded.Provenance)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("reading recovery changed the saved plan", err)
	}
}
