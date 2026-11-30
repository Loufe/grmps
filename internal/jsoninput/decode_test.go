package jsoninput

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateRequiresOneUniqueValidValueWithoutEchoingInput(t *testing.T) {
	for input, valid := range map[string]bool{
		`{"a":1}`:                  true,
		` [1, "two", null] `:       true,
		`"secret-token"`:           true,
		``:                         false,
		`{"a":1} {"b":2}`:          false,
		`{"a":1,"a":2}`:            false,
		`{"nested":{"a":1,"a":1}}`: false,
		"\"\xff\"":                 false,
		`{"secret-token":`:         false,
		`{"secret-token": NaN}`:    false,
	} {
		err := Validate([]byte(input))
		if (err == nil) != valid {
			t.Fatalf("Validate(%q) = %v", input, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Fatal("validation error echoed the input", err)
		}
	}
}

func TestDecodePreservesExactNumbersAndUnknownFields(t *testing.T) {
	var value map[string]any
	if err := Decode([]byte(`{"big":9007199254740993,"future":{"x":1.50}}`), &value); err != nil {
		t.Fatal(err)
	}
	if value["big"] != json.Number("9007199254740993") || value["future"].(map[string]any)["x"] != json.Number("1.50") {
		t.Fatal("decoding rounded numbers or lost unknown fields", value)
	}
	type request struct {
		Name string `json:"name"`
	}
	var loose, strict request
	input := []byte(`{"name":"A","extra":true}`)
	if err := Decode(input, &loose); err != nil || loose.Name != "A" {
		t.Fatal("unknown field rejected by Decode", err)
	}
	if err := DecodeStrict(input, &strict); err == nil {
		t.Fatal("DecodeStrict accepted an unknown field")
	}
	if err := DecodeStrict([]byte(`{"name":"A","name":"B"}`), &strict); err == nil || !strings.Contains(err.Error(), "unique object names") {
		t.Fatal("duplicate names decoded", err)
	}
}
