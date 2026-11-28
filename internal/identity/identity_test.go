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
