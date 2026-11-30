package importplan

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/collection/grampsxml"
	"github.com/Loufe/grmps/internal/planmodel"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
)

func TestPrepareKeepsGrampsXMLRolesNoteTypesAndDates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tree.gramps")
	data := `<database xmlns="http://gramps-project.org/xml/1.7.2/">
<events>
  <event handle="_own" id="E1"><type>Birth</type><dateval val="1880-01-01" type="about"/><place hlink="_town"/></event>
  <event handle="_other" id="E2"><type>Birth</type><dateval val="1910"/></event>
</events>
<people><person handle="_p" id="I1"><gender>F</gender><name><first>Alice</first><surname>Example</surname></name>
  <eventref hlink="_own" role="Primary"/><eventref hlink="_other" role="Witness"/><noteref hlink="_n"/></person></people>
<places><placeobj handle="_town" id="P1" type="City"><pname value="Example city"/><coord lat="45.5" long="-73.5"/></placeobj></places>
<notes><note handle="_n" id="N1" type="Transcript"><text>Synthetic transcript</text></note></notes>
</database>`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := grampsxml.Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:_p"}, MaxPeople: 10})
	if err != nil {
		t.Fatal(err)
	}
	matches := []Match{}
	for _, record := range bundle.Records {
		if record.Kind != "name" {
			matches = append(matches, Match{Source: record.Ref, Kind: planmodel.Kind(record.Kind), Action: ActionCreate})
		}
	}
	fake := grampsfake.New(t)
	result, err := Prepare(t.Context(), fake.Client(), bundle, preparationMapping(t, fake, bundle, matches), PrepareOptions{})
	if err != nil {
		t.Fatal(err, result.Issues)
	}
	links, noteType, birth, place := map[string][2]string{}, "", resource.Object(nil), resource.Object(nil)
	for _, op := range result.Operations {
		if op.Type == "event" && len(op.EventLinks) > 0 {
			links[op.Ref] = [2]string{op.EventLinks[0].Input.Str("role"), op.EventLinks[0].Primary}
		}
		if op.Type == "event" && op.Key == OperationKey("event:_own") {
			birth, _ = op.Input["date"].(resource.Object)
		}
		if op.Type == "place" {
			place = op.Input
		}
		if op.Type == "note" && op.Key == OperationKey("note:_n") {
			noteType = op.Input.Str("type")
		}
	}
	if links["$"+OperationKey("event:_own")] != [2]string{"Primary", "birth"} || links["$"+OperationKey("event:_other")] != [2]string{"Witness", ""} {
		t.Fatal("native event roles lost", links)
	}
	if noteType != "Transcript" || birth.Str("modifier") != "3" || place.Str("place_type") != "City" || place.Str("lat") != "45.5" {
		t.Fatal("native note type, date or place details lost", noteType, birth, place)
	}
}

func TestPrepareKeepsGrampsXMLConfidenceAttributesAddressesAndAssociations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tree.gramps")
	data := `<database xmlns="http://gramps-project.org/xml/1.7.2/">
<events><event handle="_e" id="E1"><type>Birth</type><dateval val="1880"/><attribute type="Age" value="0"><citationref hlink="_c"/></attribute></event></events>
<people>
  <person handle="_p" id="I1"><gender>F</gender>
    <name type="Married Name"><first>Alice</first><surname prefix="van">Example</surname></name>
    <eventref hlink="_e" role="Primary"/>
    <address priv="1"><street>1 Example Road</street><locality>Example quarter</locality><city>Example town</city><state>Example state</state><postal>00000</postal><country>Example country</country><citationref hlink="_c"/></address>
    <attribute type="Occupation" value="Weaver"><citationref hlink="_c"/><noteref hlink="_n"/></attribute>
    <personref hlink="_q" rel="Godmother"><citationref hlink="_c"/></personref>
  </person>
  <person handle="_q" id="I2"><gender>F</gender><name><first>Beth</first><surname>Example</surname></name></person>
</people>
<citations><citation handle="_c" id="C1"><page>Entry 7</page><confidence>4</confidence><sourceref hlink="_s"/></citation></citations>
<sources><source handle="_s" id="S1"><stitle>Example register</stitle></source></sources>
<notes><note handle="_n" id="N1" type="General"><text>Synthetic note</text></note></notes>
</database>`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := grampsxml.Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range s.Diagnostics {
		if d.Code == "unconverted" {
			t.Fatal("supported Gramps XML content reported as unconverted", d)
		}
	}
	bundle, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:_p", "person:_q"}, MaxPeople: 10})
	if err != nil {
		t.Fatal(err)
	}
	matches := []Match{}
	for _, record := range bundle.Records {
		if !slices.Contains([]string{"name", "attribute", "address", "association"}, record.Kind) {
			matches = append(matches, Match{Source: record.Ref, Kind: planmodel.Kind(record.Kind), Action: ActionCreate})
		}
	}
	fake := grampsfake.New(t)
	result, err := Prepare(t.Context(), fake.Client(), bundle, preparationMapping(t, fake, bundle, matches), PrepareOptions{})
	if err != nil {
		t.Fatal(err, result.Issues)
	}
	if len(result.Issues) != 0 {
		t.Fatal("supported Gramps XML content required review", result.Issues)
	}
	citation, note := "$"+OperationKey("citation:_c"), "$"+OperationKey("note:_n")
	var person, event, confidence, association any
	var name resource.Object
	for _, op := range result.Operations {
		switch {
		case op.Type == "person" && op.Key == OperationKey("person:_p"):
			person, name = op.Input, op.Names[0].Input
		case op.Type == "event" && op.Key == OperationKey("event:_e"):
			event = op.Input["attribute_list"]
		case op.Type == "citation" && op.Key == OperationKey("citation:_c"):
			confidence = op.Input["confidence"]
		case op.Type == "person" && len(op.PersonRefs) > 0:
			association = []any{op.Ref, op.PersonRefs[0]}
		}
	}
	want := resource.Object{
		"attribute_list": []any{map[string]any{"type": "Occupation", "value": "Weaver", "private": false, "citation_list": []any{citation}, "note_list": []any{note}}},
		"address_list":   []any{map[string]any{"street": "1 Example Road", "locality": "Example quarter", "city": "Example town", "state": "Example state", "postal": "00000", "country": "Example country", "phone": "", "private": true, "citation_list": []any{citation}}},
	}
	got := person.(resource.Object)
	if !reflect.DeepEqual(got["attribute_list"], want["attribute_list"]) || !reflect.DeepEqual(got["address_list"], want["address_list"]) {
		t.Fatalf("person attributes or addresses lost:\n got %#v\nwant %#v", got, want)
	}
	if !reflect.DeepEqual(event, []any{map[string]any{"type": "Age", "value": "0", "private": false, "citation_list": []any{citation}}}) {
		t.Fatalf("event attribute lost: %#v", event)
	}
	if confidence != int64(4) {
		t.Fatal("citation confidence lost", confidence)
	}
	godmother := resource.Object{"ref": "$" + OperationKey("person:_q"), "rel": "Godmother", "private": false, "citation_list": []any{citation}}
	if !reflect.DeepEqual(association, []any{"$" + OperationKey("person:_p"), godmother}) {
		t.Fatalf("association lost: %#v", association)
	}
	surnames, _ := name["surname_list"].([]any)
	if name.Str("type") != "Married Name" || len(surnames) != 1 || surnames[0].(map[string]any)["prefix"] != "van" {
		t.Fatal("name type or surname prefix lost", name)
	}
}

func TestPrepareKeepsGrampsXMLURLTypesAndSourceAbbreviations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tree.gramps")
	data := `<database xmlns="http://gramps-project.org/xml/1.7.2/">
<people><person handle="_p" id="I1"><gender>F</gender><name><first>Alice</first><surname>Example</surname></name>
  <url href="mailto:alice@example.org" type="E-mail" description="Mail"/>
  <url href="https://example.org/alice" description="Page"/>
  <citationref hlink="_c"/></person></people>
<citations><citation handle="_c" id="C1"><page>Entry 7</page><confidence>2</confidence><sourceref hlink="_s"/></citation></citations>
<sources><source handle="_s" id="S1"><stitle>Example register</stitle><sauthor>Example parish</sauthor><sabbrev>ExReg</sabbrev></source></sources>
</database>`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := grampsxml.Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := s.Extract(t.Context(), collection.Selection{People: []string{"person:_p"}, MaxPeople: 10})
	if err != nil {
		t.Fatal(err)
	}
	matches := []Match{}
	for _, record := range bundle.Records {
		if !slices.Contains([]string{"name", "url"}, record.Kind) {
			matches = append(matches, Match{Source: record.Ref, Kind: planmodel.Kind(record.Kind), Action: ActionCreate})
		}
	}
	fake := grampsfake.New(t)
	result, err := Prepare(t.Context(), fake.Client(), bundle, preparationMapping(t, fake, bundle, matches), PrepareOptions{})
	if err != nil {
		t.Fatal(err, result.Issues)
	}
	types := map[string]string{}
	var source resource.Object
	for _, op := range result.Operations {
		for _, url := range op.URLs {
			types[url.Str("path")] = url.Str("type")
		}
		if op.Type == "source" && op.Key == OperationKey("source:_s") {
			source = op.Input
		}
		if op.Type == "note" && strings.Contains(op.Input.Obj("text").Str("string"), "ExReg") {
			t.Fatal("native source abbreviation repeated in an evidence note", op.Input)
		}
	}
	if !reflect.DeepEqual(types, map[string]string{"mailto:alice@example.org": "E-mail", "https://example.org/alice": "Web Home"}) {
		t.Fatal("URL types not taken from the record", types)
	}
	if source.Str("abbrev") != "ExReg" || source.Str("author") != "Example parish" {
		t.Fatal("source abbreviation not written natively", source)
	}
}
