package job

import (
	"encoding/json"
	"testing"

	"github.com/Loufe/grmps/internal/gramps"
)

var invalidJobIDs = []string{"", ".", "..", "../job", "a/b", `a\b`, "a\x00b", "a\nb", "a\rb", "a\tb", " job", "job ", "a b", "a\u0085b", "a\u00a0b", "a\x7fb"}

func TestNativeResponseSeparatesEnvelopeFromResultPolicy(t *testing.T) {
	for _, body := range []string{`null`, `false`, `0`, `9007199254740993`, `"text\n"`, `[]`, `{}`, `{"task_id":"synchronous-field"}`} {
		t.Run(body, func(t *testing.T) {
			parsed, err := ParseNativeResponse(gramps.Request{}, []byte(body))
			if err != nil || !parsed.Complete || parsed.JobID != "" {
				t.Fatal("valid synchronous JSON rejected", parsed, err)
			}
			encoded, err := json.Marshal(parsed.Result)
			if err != nil || string(encoded) != body {
				t.Fatal("native result changed", string(encoded), err)
			}
		})
	}
	for _, id := range []string{"job-1", "abc_123", "074eb1b4-cd1a-47ec-8d1b-93c762b85316"} {
		body, _ := json.Marshal(namedObject{"task": namedObject{"id": id}, "extra": "retained by caller"})
		parsed, err := ParseNativeResponse(gramps.Request{}, body)
		if err != nil || parsed.Complete || parsed.JobID != id || parsed.Result != nil {
			t.Fatal("native job envelope lost", parsed, err)
		}
		parsed, err = ParseNativeValue(gramps.Request{}, namedObject{"task": namedObject{"id": id}})
		if err != nil || parsed.JobID != id {
			t.Fatal("typed object envelope rejected", parsed, err)
		}
	}
}

func TestNativeResponseRejectsMalformedEnvelopesAndTrailingJSON(t *testing.T) {
	for _, body := range []string{"", `{`, `[] []`, `null false`, `{"task":null}`, `{"task":[]}`, `{"task":"job"}`, `{"task":{}}`, `{"task":{"id":null}}`, `{"task":{"id":123}}`, `{"task":{"id":true}}`} {
		if _, err := ParseNativeResponse(gramps.Request{}, []byte(body)); err == nil {
			t.Fatal("invalid native response accepted", body)
		}
	}
	for _, id := range invalidJobIDs {
		body, _ := json.Marshal(namedObject{"task": namedObject{"id": id}})
		if _, err := ParseNativeResponse(gramps.Request{}, body); err == nil {
			t.Fatalf("invalid native job ID accepted: %q", id)
		}
	}
	if ValidateID(string([]byte{0xff})) == nil {
		t.Fatal("invalid UTF-8 job ID accepted")
	}
}
