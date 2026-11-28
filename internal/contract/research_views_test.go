package contract_test

import (
	"path/filepath"
	"testing"

	"github.com/Loufe/grmps/internal/dates"
	"github.com/Loufe/grmps/internal/resource"
)

func TestNativeExpandedResearchViewsContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	person := s.written(t, "", "people", "create", "--given", "Witness")
	county := s.written(t, "", "places", "create", "--title", "County")
	town := s.written(t, "", "places", "create", "--title", "Town", "--set", "lat=43.1", "--set", "long=-79.1", "--link-add", `placeref_list={"ref":"`+county.Str("handle")+`","date":"before 1900"}`)
	event := s.written(t, "", "events", "create", "--type", "Census", "--date", "1880", "--place", town.Str("handle"), "--to", "person:"+person.Str("handle"), "--role", "Witness")
	repository := s.written(t, "", "repositories", "create", "--name", "Archive", "--type", "Archive")
	source := s.written(t, "", "sources", "create", "--title", "Register", "--author", "Recorder", "--link-add", `reporef_list={"ref":"`+repository.Str("handle")+`","call_number":"A12","media_type":"Book"}`)
	citation := s.written(t, "", "citations", "create", "--source", source.Str("handle"), "--page", "42", "--to", "event:"+event.Str("handle"))
	s.command(t, "", "people", "edit", person.Str("handle"), "--link-replace", `event_ref_list={"match":{"ref":"`+event.Str("handle")+`","role":"Witness"},"value":{"attribute_list":[{"type":"Detail","value":"Witness evidence","citation_list":["`+citation.Str("handle")+`"]}],"private":true}}`)
	file := filepath.Join(t.TempDir(), "image.png")
	writeOCRFixture(t, file)
	media := s.written(t, "", "media", "upload", file, "--to", "citation:"+citation.Str("handle"))
	s.command(t, "", "media", "faces", "tag", media.Str("handle"), "--person", person.Str("handle"), "--region", "10,20,30,40")
	view := s.command(t, "", "events", "show", event.Str("handle"))
	participants := resource.List(view.Obj("participants")["records"])
	if len(participants) != 1 || participants[0].Obj("owner").Str("name") != "Witness" {
		t.Fatal("native participants lost", view)
	}
	refs := resource.List(participants[0]["references"])
	if len(refs) != 1 || refs[0].Obj("metadata").Str("role") != "Witness" || refs[0].Obj("metadata")["private"] != true || len(resource.List(refs[0]["attributes"])) != 1 || len(resource.List(resource.List(refs[0]["attributes"])[0]["evidence"])) != 1 {
		t.Fatal("native event reference metadata or evidence lost", refs)
	}
	view = s.command(t, "", "citations", "show", citation.Str("handle"))
	locations := resource.List(view.Obj("source")["repositories"])
	if view.Str("page") != "42" || view.Obj("source").Str("author") != "Recorder" || len(locations) != 1 || locations[0].Obj("reference").Str("call_number") != "A12" {
		t.Fatal("native provenance lost", view)
	}
	view = s.command(t, "", "media", "show", media.Str("handle"), "--sections", "provenance")
	if view.Obj("original").Str("checksum") == "" || view.Obj("owners").Str("count") != "2" {
		t.Fatal("native original/owners lost", view)
	}
	view = s.command(t, "", "places", "show", town.Str("handle"), "--sections", "hierarchy")
	links := resource.List(view.Obj("hierarchy")["links"])
	if view["sections_complete"] != true || len(links) != 1 || dates.DateText(links[0].Obj("reference").Obj("date")) != "before 1900" {
		t.Fatal("native historical hierarchy lost", view)
	}
	view = s.command(t, "", "events", "show", event.Str("handle"), event.Str("handle"), "--sections", "participants", "--keys", "participants.records.owner.name")
	if view.Str("count") != "2" || view["complete"] != true || len(resource.List(view["records"])) != 2 {
		t.Fatal("expanded multi-record order lost", view)
	}
	secondPerson := s.written(t, "", "people", "create", "--given", "Second witness")
	secondEvent := s.written(t, "", "events", "create", "--type", "Census", "--date", "1900", "--place", county.Str("handle"), "--to", "person:"+secondPerson.Str("handle"), "--role", "Witness")
	view = s.command(t, "", "events", "show", secondEvent.Str("handle"), event.Str("handle"), secondEvent.Str("handle"), "--sections", "participants,evidence", "--keys", "handle,participants.records.owner.name")
	views := resource.List(view["records"])
	for i, name := range []string{"Second witness", "Witness", "Second witness"} {
		participants := resource.List(views[i].Obj("participants")["records"])
		if len(participants) != 1 || participants[0].Obj("owner").Str("name") != name || views[i].Str("handle") != []string{secondEvent.Str("handle"), event.Str("handle"), secondEvent.Str("handle")}[i] {
			t.Fatal("native distinct-root expansion changed requested views", view)
		}
	}
}
