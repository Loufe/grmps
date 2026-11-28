package output

import (
	"strings"
	"testing"
)

func TestTextNestedEvidenceRetainsDistinctRepositoryLocators(t *testing.T) {
	got := renderedText(t, `{"events":{"records":[{"event":{"gramps_id":"E1","type":"Birth","evidence":[
        {"gramps_id":"C1","page":"Folio 3","source":{"gramps_id":"S1","title":"Parish register","repositories":[{"repository":{"gramps_id":"R1","name":"County Archive","urls":[{"description":"Catalogue","path":"https://example.org/first"}]},"call_number":"MS 42"}]}},
        {"gramps_id":"C2","page":"Page 8","source":{"gramps_id":"S2","title":"Civil register","repositories":[{"repository":{"gramps_id":"R2","name":"City Archive","urls":[{"description":"Catalogue","path":"https://example.org/second"}]},"call_number":"VOL 9"}]}}
    ]}}],"count":1,"total":1,"complete":true}}`)
	want := "events (1):\n" +
		"  E1 Birth\n" +
		"    evidence:\n" +
		"      C1 Folio 3, S1 Parish register\n" +
		"        repositories:\n" +
		"          R1 County Archive (call number MS 42)\n" +
		"            urls: Catalogue (path https://example.org/first)\n" +
		"      C2 Page 8, S2 Civil register\n" +
		"        repositories:\n" +
		"          R2 City Archive (call number VOL 9)\n" +
		"            urls: Catalogue (path https://example.org/second)\n"
	if got != want {
		t.Fatalf("nested evidence:\n%s\nwant:\n%s", got, want)
	}
	for _, marker := range []string{"C1 ", "C2 ", "MS 42", "VOL 9", "https://example.org/first", "https://example.org/second"} {
		if strings.Count(got, marker) != 1 {
			t.Fatalf("locator duplicated or missing: %q in %s", marker, got)
		}
	}
}

func TestTextBatchFamilyRetainsSectionBounds(t *testing.T) {
	got := renderedText(t, `{"records":[{"gramps_id":"F1","type":"Married","sections_complete":false,
        "section_status":{"children":{"count":1,"total":25,"complete":false},"events":{"count":1,"total":4,"complete":false}},
        "children":{"records":[{"person":{"gramps_id":"I1","name":"Selected child"},"reference":{"ref":"child","frel":"Birth"}}],"count":1,"total":25,"complete":false},
        "events":{"records":[{"event":{"gramps_id":"E1","type":"Marriage"},"reference":{"ref":"event","role":"Family"}}],"count":1,"total":4,"complete":false}
    }],"count":1,"total":1,"complete":true}`)
	want := "F1 Married (sections complete false)\n" +
		"  children (1 of 25, incomplete): I1 Selected child (frel Birth)\n" +
		"  events (1 of 4, incomplete): E1 Marriage (role Family)\n" +
		"1 record\n"
	if got != want {
		t.Fatalf("batch family bounds:\n%s\nwant:\n%s", got, want)
	}
}

func TestTextIncompleteEmptySectionRetainsNativeTotal(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		body := `{"gramps_id":"F1","sections_complete":false,"section_status":{"evidence":{"count":0,"total":25,"complete":false}},"evidence":{"records":[],"count":0,"total":25,"complete":false}}`
		if wrapped {
			body = `{"records":[` + body + `],"count":1,"total":1,"complete":true}`
		}
		got := renderedText(t, body)
		if !strings.Contains(got, "evidence (0 of 25, incomplete):") {
			t.Fatalf("wrapped=%t lost an unread section's total:\n%s", wrapped, got)
		}
		if strings.Contains(got, "section status") {
			t.Fatalf("native bookkeeping leaked:\n%s", got)
		}
	}
}
