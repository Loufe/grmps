package grampsxml

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
)

func readEventReferences(t *testing.T, people string) *collection.Snapshot {
	t.Helper()
	xml := `<database xmlns="http://gramps-project.org/xml/1.7.2/"><events><event handle="early"><type>Birth</type><dateval val="1880"/></event><event handle="late"><type>Birth</type><dateval val="1900"/></event></events>` + people + `</database>`
	path := filepath.Join(t.TempDir(), "source.gramps")
	if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSharedEventsRetainPerPersonVitalPreferences(t *testing.T) {
	alice := `<person handle="alice"><eventref hlink="early"/><eventref hlink="late" role="Primary"/><eventref hlink="late" role="Witness" priv="1"/></person>`
	pat := `<person handle="pat"><eventref hlink="late" role="Primary"/></person>`
	for _, people := range []string{alice + pat, pat + alice} {
		s := readEventReferences(t, "<people>"+people+"</people>")
		for person, want := range map[string]string{"alice": "early", "pat": "late"} {
			p, _ := s.Get("person:" + person)
			if got := s.Vitals(p)["birth"]; got == nil || got.Ref != "event:"+want {
				t.Fatalf("%s's birth inherited another person's preference: %v", person, got)
			}
		}
		links := s.Outgoing("person:alice")
		if len(links) != 3 || !links[0].PreferredVital() || links[1].PreferredVital() || links[2].EventRole() != "Witness" || links[2].Private == nil || !*links[2].Private || *links[1].Private {
			t.Fatal("participation role/privacy/preference lost", links)
		}
		for i, link := range links {
			if link.Event.Order == nil || *link.Event.Order != i {
				t.Fatalf("reference order %d lost: %v", i, link)
			}
		}
		for _, ref := range []string{"event:early", "event:late"} {
			e, _ := s.Get(ref)
			if len(e.Raw) != 1 || e.Raw["GrampsXML"] == nil {
				t.Fatal("per-person preference written onto shared event", e)
			}
		}
	}
}

func TestAbsentXMLFamilyRoleUsesNativePrimaryDefault(t *testing.T) {
	s := readEventReferences(t, `<families><family handle="family"><eventref hlink="early"/></family></families>`)
	refs := s.Outgoing("family:family")
	if len(refs) != 1 || refs[0].EventRole() != "Primary" {
		t.Fatal("family reference changed the native default", refs)
	}
}
