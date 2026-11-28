package resource

import "testing"

func TestDecodeHTMLEntitiesOnlyDecodesTerminatedReferences(t *testing.T) {
	for _, test := range []struct{ text, want string }{
		{"&copy 1900", "&copy 1900"},
		{"&copy; 1900", "© 1900"},
		{"Robert&apos;s &amp; Anne", "Robert's & Anne"},
		{"&#233;t&#xE9; &#XE9;", "été é"},
		{"&#233 and &#xE9 and &amp", "&#233 and &#xE9 and &amp"},
		{"&notit; &unknown; &;", "&notit; &unknown; &;"},
		{"&#0; &#xD800; &#x110000; &#9999999;", "&#0; &#xD800; &#x110000; &#9999999;"},
		{"&amp;lt;", "&lt;"},
		{"Éloïse &semi;", "Éloïse ;"},
	} {
		if got := DecodeHTMLEntities(test.text); got != test.want {
			t.Errorf("DecodeHTMLEntities(%q) = %q, want %q", test.text, got, test.want)
		}
		if found := len(HTMLEntities(test.text)) > 0; found != (test.text != test.want) {
			t.Errorf("HTMLEntities(%q) found=%v disagrees with decoding", test.text, found)
		}
	}
	entities := HTMLEntities("é &amp; x")
	if len(entities) != 1 || entities[0] != (HTMLEntity{Start: 3, End: 8, Decoded: "&"}) {
		t.Fatal("entity offsets must be bytes in the scanned text", entities)
	}
}
