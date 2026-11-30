// Package jsoninput validates JSON before decoding it with exact numbers.
package jsoninput

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
)

// Validate requires one complete JSON value, unique object names and valid
// Unicode. Keep errors free of input snippets, which may contain credentials.
func Validate(data []byte) error {
	if !jsontext.Value(data).IsValid() {
		return errors.New("invalid JSON: expected one value with unique object names and valid Unicode")
	}
	return nil
}

// Decode preserves unknown object fields and exact numbers.
func Decode(data []byte, value any) error { return decode(data, value, false) }

// DecodeStrict also rejects unknown fields in structured requests.
func DecodeStrict(data []byte, value any) error { return decode(data, value, true) }

func decode(data []byte, value any, strict bool) error {
	if err := Validate(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if strict {
		decoder.DisallowUnknownFields()
	}
	return decoder.Decode(value)
}
