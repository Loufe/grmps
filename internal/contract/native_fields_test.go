package contract_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
)

// TestNativeAPICoverageContract checks that the pinned server advertises
// exactly the classified operations and schemas. It then writes every native
// record class with populated nested objects through typed commands, checks
// that each supplied field reads back unchanged and that native records match
// the validation schema: the advertised API schema with
// schema.NativeFieldDifferences applied.
func TestNativeAPICoverageContract(t *testing.T) {
	requireContract(t)
	s := startServer(t)
	capabilities := s.command(t, "", "capabilities")
	operations, schemas := capabilities.Obj("operations"), capabilities.Obj("schemas")
	for _, differences := range []any{operations["missing"], operations["added"], schemas["missing"], schemas["added"], schemas["changed"]} {
		if items, ok := differences.([]any); !ok || len(items) > 0 {
			t.Fatal("pinned server differs from the embedded contract", capabilities)
		}
	}
	if capabilities["tested_versions"] != true {
		t.Fatal("pinned server differs from the embedded contract", capabilities)
	}
	date := func(year int) string {
		return fmt.Sprintf(`{"calendar":0,"modifier":0,"quality":0,"newyear":0,"dateval":[2,3,%d,false]}`, year)
	}
	observed := map[string]bool{}
	problems := map[string]bool{}
	check := func(collection resource.Type, input, handle string) string {
		t.Helper()
		stored := s.stored(t, collection, handle)
		var want resource.Object
		if err := jsoninput.Decode([]byte(input), &want); err != nil {
			t.Fatal(err)
		}
		if path := subsetMismatch(map[string]any(want), map[string]any(stored), collection.Name); path != "" {
			t.Errorf("%s field did not round-trip at %s: %v", collection, path, stored)
		}
		found, err := schema.CheckNativeFields(collection.Kind(), stored, observed)
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range found {
			problems[problem] = true
		}
		return handle
	}
	create := func(collection resource.Type, input string, args ...string) string {
		t.Helper()
		created := s.written(t, "", append([]string{collection.Name, "create", "--input", input}, args...)...)
		return check(collection, input, created.Str("handle"))
	}

	tag := create(resource.Tags, `{"name":"Synthetic review","color":"#000000ff0000","priority":3}`)
	note := create(resource.Notes, `{"type":"Research","format":0,"private":false,"tag_list":["`+tag+`"],"text":{"string":"Synthetic note","tags":[{"name":"bold","value":null,"ranges":[[0,9]]}]}}`)
	repository := create(resource.Repositories, `{"name":"Synthetic archive","type":"Archive","note_list":["`+note+`"],"urls":[{"path":"https://example.org/archive","type":"Web Home","desc":"Catalogue","private":false}],"address_list":[{"street":"1 Example Road","locality":"","city":"Exampleton","county":"","state":"","country":"Exampleland","postal":"0000","phone":"","private":false,"date":`+date(1990)+`,"citation_list":[],"note_list":[]}]}`)
	source := create(resource.Sources, `{"title":"Synthetic register","author":"Example clerk","pubinfo":"Example parish","abbrev":"SR","note_list":["`+note+`"],"attribute_list":[{"type":"Custom status","value":"Open","private":false}],"reporef_list":[{"ref":"`+repository+`","call_number":"R-1","media_type":"Book","note_list":[],"private":false}]}`)
	citation := create(resource.Citations, `{"source_handle":"`+source+`","page":"Entry 1","confidence":3,"date":`+date(1900)+`,"attribute_list":[{"type":"Custom status","value":"Checked","private":false}],"note_list":["`+note+`"]}`)
	parent := create(resource.Places, `{"title":"Exampleland","name":{"value":"Exampleland","lang":"en","date":`+date(1800)+`},"place_type":"Country"}`)
	place := create(resource.Places, `{"title":"Exampleton","name":{"value":"Exampleton","lang":"en"},"place_type":"City","code":"EX","lat":"45.5","long":"-73.5","alt_names":[{"value":"Example Town","lang":"en","date":`+date(1850)+`}],"alt_loc":[{"street":"","locality":"","city":"Exampleton","parish":"Example parish","county":"","state":"","country":"Exampleland","postal":"","phone":""}],"placeref_list":[{"ref":"`+parent+`","date":`+date(1800)+`}],"urls":[{"path":"https://example.org/place","type":"Web Home","desc":"","private":false}],"citation_list":["`+citation+`"]}`)
	event := create(resource.Events, `{"type":"Birth","description":"Synthetic birth","date":`+date(1900)+`,"place":"`+place+`","citation_list":["`+citation+`"],"attribute_list":[{"type":"Age","value":"0","private":false,"citation_list":["`+citation+`"],"note_list":[]}]}`)
	file := filepath.Join(t.TempDir(), "synthetic.txt")
	if err := os.WriteFile(file, []byte("Synthetic register page"), 0600); err != nil {
		t.Fatal(err)
	}
	media := s.written(t, "", "media", "upload", file).Str("handle")
	mediaInput := `{"desc":"Synthetic register page","date":` + date(1901) + `,"citation_list":["` + citation + `"],"attribute_list":[{"type":"Custom status","value":"Scanned","private":false,"citation_list":[],"note_list":["` + note + `"]}]}`
	s.command(t, "", "media", "edit", media, "--input", mediaInput)
	check(resource.Media, mediaInput, media)
	other := create(resource.People, `{"primary_name":{"first_name":"Other","surname_list":[{"surname":"Example","primary":true}]},"gender":1}`)
	name := `{"first_name":"Alex","call":"Alex","nick":"Al","famnick":"","title":"","suffix":"","type":"Birth Name","group_as":"","sort_as":0,"display_as":0,"private":false,"date":` + date(1900) + `,"citation_list":["` + citation + `"],"note_list":[],"surname_list":[{"surname":"Example","prefix":"","connector":"","origintype":"Given","primary":true}]}`
	person := create(resource.People, `{"gender":0,"private":false,"primary_name":`+name+`,"alternate_names":[`+strings.Replace(name, `"Birth Name"`, `"Also Known As"`, 1)+`],
		"event_ref_list":[{"ref":"`+event+`","role":"Primary","private":false,"citation_list":["`+citation+`"],"note_list":["`+note+`"],"attribute_list":[{"type":"Age","value":"0","private":false,"citation_list":[],"note_list":[]}]}],
		"attribute_list":[{"type":"Nickname","value":"Ally","private":false,"citation_list":["`+citation+`"],"note_list":[]}],
		"address_list":[{"street":"2 Example Road","locality":"","city":"Exampleton","county":"","state":"","country":"Exampleland","postal":"","phone":"","private":false,"date":`+date(1920)+`,"citation_list":[],"note_list":[]}],
		"urls":[{"path":"https://example.org/person","type":"Web Home","desc":"Profile","private":false}],
		"lds_ord_list":[{"type":1,"temple":"","status":0,"place":"`+place+`","famc":"","private":false,"date":`+date(1950)+`,"citation_list":[],"note_list":[]}],
		"person_ref_list":[{"ref":"`+other+`","rel":"Godfather","private":false,"citation_list":["`+citation+`"],"note_list":[]}],
		"media_list":[{"ref":"`+media+`","rect":[0,0,50,50],"private":false,"citation_list":[],"note_list":[],"attribute_list":[{"type":"Custom status","value":"Cropped","private":false,"citation_list":[],"note_list":[]}]}],
		"citation_list":["`+citation+`"],"note_list":["`+note+`"],"tag_list":["`+tag+`"]}`)
	family := create(resource.Families, `{"type":"Married","event_ref_list":[{"ref":"`+event+`","role":"Family","private":false,"citation_list":["`+citation+`"],"note_list":[],"attribute_list":[]}],"attribute_list":[{"type":"Number of Children","value":"1","private":false,"citation_list":[],"note_list":[]}],"lds_ord_list":[{"type":2,"temple":"","status":0,"place":"","famc":"","private":false,"citation_list":[],"note_list":[]}]}`,
		"--father", other, "--child", person, "--child-citation", citation, "--child-note", note)
	check(resource.People, `{"parent_family_list":["`+family+`"]}`, person)

	for _, difference := range schema.NativeFieldDifferences() {
		field := difference.Class + "." + difference.Field
		if !observed[difference.Class] || difference.Native != observed[field] {
			t.Errorf("native readback contradicts declared difference %+v", difference)
		}
	}
	if len(problems) > 0 {
		t.Errorf("native records differ from the validation schema; update schema.NativeFieldDifferences:\n%s", strings.Join(slices.Sorted(maps.Keys(problems)), "\n"))
	}
}

// subsetMismatch returns the first path where want is not contained in got.
// Objects may gain native defaults; arrays and scalars must match exactly.
func subsetMismatch(want, got any, path string) string {
	switch want := want.(type) {
	case map[string]any:
		object, ok := got.(map[string]any)
		if !ok {
			return path
		}
		for _, key := range slices.Sorted(maps.Keys(want)) {
			if mismatch := subsetMismatch(want[key], object[key], path+"."+key); mismatch != "" {
				return mismatch
			}
		}
	case []any:
		items, ok := got.([]any)
		if !ok || len(items) != len(want) {
			return path
		}
		for i := range want {
			if mismatch := subsetMismatch(want[i], items[i], fmt.Sprintf("%s[%d]", path, i)); mismatch != "" {
				return mismatch
			}
		}
	default:
		if !reflect.DeepEqual(want, got) {
			return path
		}
	}
	return ""
}
