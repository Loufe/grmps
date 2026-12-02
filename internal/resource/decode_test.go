package resource_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/resource/schema"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestDecodeJSONRefusesNullAndMalformedResponses(t *testing.T) {
	for _, body := range []string{"null", " null ", "", "{", `{"handle":"h"} {}`} {
		if _, err := resource.DecodeJSON[resource.Object]([]byte(body), "invalid synthetic object"); err == nil || err.Error() != "invalid synthetic object" {
			t.Fatalf("object response %q: %v", body, err)
		}
		if _, err := resource.DecodeJSON[[]resource.Object]([]byte(body), "invalid synthetic array"); err == nil || err.Error() != "invalid synthetic array" {
			t.Fatalf("array response %q: %v", body, err)
		}
	}
	empty, err := resource.DecodeJSON[[]resource.Object]([]byte("[]"), "invalid synthetic array")
	if err != nil || empty == nil {
		t.Fatal("empty array was not kept as an empty list", empty, err)
	}
	record, err := resource.DecodeJSON[resource.Object]([]byte(`{"future":9007199254740993}`), "invalid synthetic object")
	if err != nil || record.Str("future") != "9007199254740993" {
		t.Fatal("object response lost its exact number", record, err)
	}
}

func TestDecodeRequiresOneCompleteDocumentWithoutDroppingNativeFields(t *testing.T) {
	for _, trailing := range []string{"", " \n\t", ` {"second":true}`, " garbage", " null", " 42", " []"} {
		data := []byte(`{"handle":"h","future":{"number":9007199254740993}}` + trailing)
		var value resource.Object
		err := jsoninput.Decode(data, &value)
		valid := trailing == "" || trailing == " \n\t"
		if (err == nil) != valid {
			t.Fatalf("trailing input %q: %v", trailing, err)
		}
		if valid && value.Obj("future").Str("number") != "9007199254740993" {
			t.Fatal("native extension or exact number lost", value)
		}
	}
	var strict struct {
		Handle string `json:"handle"`
	}
	for _, data := range []string{`{"handle":"h"} {}`, `{"handle":"h"}garbage`, `{"handle":"h","typo":true}`} {
		if err := jsoninput.DecodeStrict([]byte(data), &strict); err == nil {
			t.Fatal("strict document accepted trailing or unknown input", data)
		}
	}
}

func TestStoredRejectsMalformedJSONBeforeReturningSnapshot(t *testing.T) {
	for _, body := range []string{
		`{"handle":"h","future":true} {"ignored":true}`,
		`{"handle":"h","future":true} garbage`,
		`{"handle":"other","handle":"h"}`,
		"{\"handle\":\"h\",\"future\":\"\xff\"}",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			testcheck.Check(t).Result(fmt.Fprint(w, body))
		}))
		client, _, err := gramps.New(gramps.Config{URL: srv.URL, Timeout: time.Second, Version: "test", VerifiedVersion: schema.OpenAPIVersion, Session: gramps.Session{Tokens: gramps.Tokens{Access: "synthetic-token"}}})
		if err != nil {
			t.Fatal(err)
		}
		value, err := resource.Stored(t.Context(), client, resource.People, "h")
		srv.Close()
		if err == nil || value != nil {
			t.Fatal("malformed response became a writable snapshot", value, err)
		}
	}
}

func TestDecodeRejectsDuplicateNamesAndInvalidUnicodeBeforeChangingOutput(t *testing.T) {
	for _, input := range []string{
		`{"x":1,"x":2}`,
		`{"x":1,"\u0078":2}`,
		`{"future":[{"x":1,"x":2}]}`,
		"{\"x\":\"\xff\"}",
		"{\"\xff\":1}",
		`{"x":"\ud800"}`,
	} {
		for _, decode := range []func([]byte, any) error{jsoninput.Decode, jsoninput.DecodeStrict} {
			value := resource.Object{"unchanged": true}
			if err := decode([]byte(input), &value); err == nil {
				t.Fatalf("accepted malformed JSON: %q", input)
			}
			if len(value) != 1 || value["unchanged"] != true {
				t.Fatal("validation changed the destination", value)
			}
		}
	}
}

func FuzzDecodeDocument(f *testing.F) {
	for _, data := range []string{"", "null", "{}", "[1,2,3] \n", `{"future":9007199254740993}`, "1e100000", `{} {}`, `{}garbage`, `{"x":"\\u0000"}`, `{"x":1,"\u0078":2}`, "{\"x\":\"\xff\"}", `{"x":"\ud800"}`} {
		f.Add([]byte(data))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var value any
		err := jsoninput.Decode(data, &value)
		if (err == nil) != jsontext.Value(data).IsValid() {
			t.Fatalf("document validity differs: %q, %v", data, err)
		}
		if err == nil {
			encoded, err := resource.Encode(value)
			if err != nil || !json.Valid(encoded) {
				t.Fatal("valid native JSON failed round trip", err)
			}
		}
	})
}
