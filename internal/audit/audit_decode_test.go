package audit

import (
	"strings"
	"testing"
)

func TestDecodeRunFindingsIsStrict(t *testing.T) {
	findings, err := DecodeRunFindings([]byte(`{"records":[{"id":"sha256:1","rule":"note-duplicate","kind":"review","records":[{"type":"note","handle":"n1"}],"details":{},"suggestion":"s","acceptance":{"status":"reopened"}}],"count":1}`))
	if err != nil || len(findings) != 1 || findings[0].Records[0].Handle != "n1" || findings[0].Acceptance.Status != "reopened" {
		t.Fatal(findings, err)
	}
	for _, data := range []string{`{"records":[{"id":"x","rule":"r","unexpected":true}]}`, `{"count":0}`, `{"records":[{"records":"n1"}]}`} {
		if _, err := DecodeRunFindings([]byte(data)); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
	if _, err := DecodeRunFindings([]byte(`{"records":[{"id":"x","extra":1}]}`)); err == nil || !strings.Contains(err.Error(), "records[0]") {
		t.Fatal("error does not locate the finding", err)
	}
}
