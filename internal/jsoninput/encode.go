package jsoninput

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
)

// Encoding preserves encoding/json's defaults, deterministic field order and
// plain HTML characters, and refuses duplicate member names.
var Encoding = jsonv2.JoinOptions(json.DefaultOptionsV1(), jsontext.EscapeForHTML(false), jsontext.AllowDuplicateNames(false))

// Encode writes a document with its trailing newline.
func Encode(value any) ([]byte, error) {
	var out bytes.Buffer
	if err := jsonv2.MarshalWrite(&out, value, Encoding); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
