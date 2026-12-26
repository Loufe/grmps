package identity

import (
	"strings"
	"testing"
)

func TestParseExternalIdentity(t *testing.T) {
	for _, test := range []struct {
		provider, value, key, attribute string
		valid                           bool
	}{
		{"ancestry", " 12:34:56 ", "ancestry/56/12:34:56", "Ancestry ID", true},
		{"ancestry", "12:34", "", "", false},
		{"ancestry", "12:0:56", "", "", false},
		{"ancestry", "12:34:x", "", "", false},
		{"familysearch", "lzx1-abc", "familysearch/family-tree/LZX1-ABC", "FamilySearch ID", true},
		{"familysearch", "LZX1ABC", "", "", false},
		{"myheritage", "1", "", "", false},
	} {
		id, err := ParseExternalIdentity(test.provider, test.value)
		if (err == nil) != test.valid {
			t.Fatalf("ParseExternalIdentity(%q, %q) = %v", test.provider, test.value, err)
		}
		if test.valid && (id.Key() != test.key || id.AttributeType() != test.attribute) {
			t.Fatalf("identity %+v: key %q, attribute %q", id, id.Key(), id.AttributeType())
		}
	}
}

func TestParseExternalReference(t *testing.T) {
	for value, want := range map[string]string{
		"FamilySearch:test-123": "familysearch/family-tree/TEST-123",
		"https://www.familysearch.org/tree/person/details/TEST-123":               "familysearch/family-tree/TEST-123",
		"https://www.familysearch.org/en/tree/person/sources/TEST-123?lang=en":    "familysearch/family-tree/TEST-123",
		"https://www.familysearch.org/ark:/61903/4:1:TEST-123":                    "familysearch/family-tree/TEST-123",
		"https://ancestors.familysearch.org/en/TEST-123/alex-example-1850-1900":   "familysearch/family-tree/TEST-123",
		"https://www.ancestry.com/family-tree/person/tree/200/person/100/facts":   "ancestry/200/100:1030:200",
		"https://www.wikitree.com/wiki/Van_Example-12":                            "wikitree/shared/Van_Example-12",
		"https://www.wikitree.com/wiki/%C3%89xample-12":                           "wikitree/shared/\u00c9xample-12",
		"https://www.wikitree.com/wiki/E\u0301xample-12":                          "wikitree/shared/\u00c9xample-12",
		"wikitree:van Example-12":                                                 "wikitree/shared/Van_Example-12",
		"https://fr-ca.findagrave.com/memorial/12345/alex-o'example":              "findagrave/shared/12345",
		"https://billiongraves.com/grave/Alex-Example/12345":                      "billiongraves/shared/12345",
		"https://gw.geneanet.org/sample?lang=en&p=alex&n=example&oc=02":           "geneanet/sample/https://gw.geneanet.org/sample?n=example&oc=2&p=alex",
		"geneanet:https://gw.geneanet.org/sample?p=alex&n=example":                "geneanet/sample/https://gw.geneanet.org/sample?n=example&p=alex",
		"https://www.geni.com/people/Alex-Example/6000000000000000001?through=1":  "geni/shared/6000000000000000001",
		"https://www.myheritage.com/person-1500001_200_200/alex-example":          "myheritage/200_200/1500001_200_200",
		"https://www.myheritage.fr/profile-ABC123-1500001/alex-example":           "myheritage/ABC123/ABC123-1500001",
		"https://www.werelate.org/wiki/Person:Alex_Example_(1)":                   "werelate/shared/Alex_Example_(1)",
		"https://www.wikidata.org/wiki/Q123":                                      "wikidata/shared/Q123",
		"https://www.nosorigines.qc.ca/GenealogieQuebec.aspx?genealogie=x&pid=12": "nosorigines/shared/12",
		"https://www.prdh-igd.com/Membership/en/PRDH/Individu/12":                 "prdh/shared/12",
	} {
		id, err := ParseExternalReference(value)
		if err != nil || id.Key() != want {
			t.Errorf("ParseExternalReference(%q) = %q, %v; want %q", value, id.Key(), err, want)
			continue
		}
		if canonical, err := id.Canonical(); err != nil || canonical != id || AttributeProvider(id.AttributeType()) != id.Provider {
			t.Errorf("%q does not round-trip: %+v, %v", value, canonical, err)
		}
	}
}

func TestParseExternalReferenceRefusesOtherPages(t *testing.T) {
	for _, value := range []string{
		"", "TEST-123", "other:1", "familysearch:", "findagrave:0",
		"https://www.familysearch.org/ark:/61903/1:1:TEST-123",
		"https://www.familysearch.org/search/collection/123",
		"https://www.ancestry.com/imageviewer/collections/1/images/2?pid=3",
		"https://www.wikitree.com/wiki/Space:Example-12", "https://www.wikitree.com/wiki/Example",
		"https://www.wikitree.com/wiki/a%2fExample-12", "https://wikitree.com.example.org/wiki/Example-12",
		"https://user@www.wikitree.com/wiki/Example-12", "https://www.wikitree.com:8443/wiki/Example-12",
		"https://www.findagrave.com/cemetery/123/example",
		"https://www.geni.com/profile-123", "https://www.werelate.org/wiki/Family:Example_(1)",
		"https://www.prdh-igd.com/Membership/en/PRDH/Famille/12",
		"https://www.nosorigines.qc.ca/GenealogieQuebec.aspx?genealogie=x&pid=1&pid=2",
	} {
		if id, err := ParseExternalReference(value); err == nil {
			t.Errorf("ParseExternalReference(%q) = %+v; want an error", value, id)
		}
	}
}

func TestCanonicalRequiresTheParsedTree(t *testing.T) {
	for _, test := range []struct {
		id    ExternalIdentity
		valid bool
	}{
		{ExternalIdentity{Provider: "familysearch", Tree: "family-tree", ID: "lzx1-abc"}, true},
		{ExternalIdentity{Provider: "familysearch", Tree: "other", ID: "LZX1-ABC"}, false},
		{ExternalIdentity{Provider: "ancestry", Tree: "56", ID: "12:34:56"}, true},
		{ExternalIdentity{Provider: "ancestry", Tree: "56", ID: "12:00:56"}, false},
	} {
		canonical, err := test.id.Canonical()
		if (err == nil) != test.valid || test.valid && canonical.Key() != test.id.Provider+"/"+test.id.Tree+"/"+strings.ToUpper(test.id.ID) {
			t.Fatal(test.id, canonical, err)
		}
	}
}

func TestIdentityTextFoldsCaseCompositionAndSpaceOnly(t *testing.T) {
	for input, want := range map[string]string{
		"  Anna   MARIA\t": "anna maria",
		"Straße":           "strasse",
		"Jose\u0301":       "jos\u00e9",
		"JOS\u00c9":        "jos\u00e9",
		"O'Neil-Smith":     "o'neil-smith",
	} {
		if got := IdentityText(input); got != want {
			t.Fatalf("IdentityText(%q) = %q, want %q", input, got, want)
		}
	}
	if IdentityText("Jos\u00e9") == IdentityText("Jose") {
		t.Fatal("accents must remain significant")
	}
}
