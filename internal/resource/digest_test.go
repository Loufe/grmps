package resource

import (
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// digestReference is the definition Digest must keep: hash the Encode bytes
// of the value decoded and encoded again, which sorts every object's members.
func digestReference(value any) (string, error) {
	body, err := Encode(value)
	if err != nil {
		return "", err
	}
	var decoded any
	if err := jsoninput.Decode(body, &decoded); err != nil {
		return "", err
	}
	if body, err = Encode(decoded); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(body)), nil
}

type digestPart struct {
	Zeta  string `json:"zeta"`
	Alpha int    `json:"alpha"`
}

type digestDocument struct {
	Name   string          `json:"name"`
	Handle string          `json:"handle,omitempty"`
	Extra  map[string]any  `json:"extra,omitempty"`
	Parts  []digestPart    `json:"parts"`
	Count  json.Number     `json:"count,omitempty"`
	Raw    json.RawMessage `json:"raw,omitempty"`
	Nested *digestDocument `json:"nested,omitempty"`
	digestPart
}

type digestEmbedded struct {
	Zulu    string         `json:"zulu"`
	Members map[string]any `json:",embed"`
}

type digestEmbeddedValue struct {
	Zulu     string         `json:"zulu"`
	Document jsontext.Value `json:",embed"`
}

func digestCases() map[string]any {
	return map[string]any{
		"nil":             nil,
		"string":          "plain",
		"number":          json.Number("9007199254740993"),
		"empty object":    Object{},
		"empty array":     []any{},
		"nil slice":       []any(nil),
		"nil map":         map[string]any(nil),
		"map":             Object{"b": "<x>&", "a": json.Number("9007199254740993")},
		"nested maps":     Object{"z": Object{"y": []any{Object{"b": true, "a": nil}}}, "a": Object{}},
		"slice of maps":   []any{Object{"handle": "h1"}, map[string]any{"b": 1, "a": 2}, []any{}},
		"escaped strings": Object{"note": "line\none\ttab \"q\" \\ \u2028\u2029 \x01\x1f \b\f <>& \x7f", "\u2028": "\x00"},
		"non-ASCII keys":  Object{"é": 1, "e": 2, "￿": 3, "😀": 4, "Z": 5, "": 6, "a\"": 7, "a": 8, "a\n": 9, "a\u0000": 10},
		"exact numbers":   []any{json.Number("1.0"), json.Number("0.10"), json.Number("-0"), json.Number("1E2"), json.Number("1e+400"), json.Number("123456789012345678901234567890"), 1.5, 3, uint64(1 << 63)},
		"struct":          digestDocument{Name: "Synthetic", Handle: "h", Parts: []digestPart{{Zeta: "z", Alpha: 1}}, Count: "2.50"},
		"struct in map":   Object{"doc": digestDocument{Name: "N", Extra: map[string]any{"y": 1, "x": digestPart{}}}},
		"map in struct":   digestDocument{Extra: map[string]any{"b": []any{Object{"d": 1, "c": 2}}, "a": "x"}, Nested: &digestDocument{Name: "inner"}},
		"embedded struct": digestDocument{digestPart: digestPart{Zeta: "zz", Alpha: 9}},
		"embedded map":    digestEmbedded{Zulu: "last", Members: map[string]any{"alpha": 1, "zz": 2}},
		"embedded value":  digestEmbeddedValue{Zulu: "z", Document: jsontext.Value(`{"b":1,"a":2}`)},
		"sorted raw":      json.RawMessage(`{"a":[1,2],"b":"x"}`),
		"raw reordering":  json.RawMessage(` { "b" : [ 1 , 2 ] , "a" : { "d" : 1E2 , "c" : -0 } } `),
		"raw escapes":     json.RawMessage(`{"a":"A\/é","b":"\u001F\u2028"}`),
		"raw escaped key": json.RawMessage(`{"\"":1,"\u0061":2}`),
		"raw invalid":     json.RawMessage("\"\xff\""),
		"raw separators":  json.RawMessage("\"\u2028\""),
		"invalid UTF-8":   Object{"k\xff": "v\xfe"},
	}
}

func TestDigestMatchesDecodeAndReencode(t *testing.T) {
	for name, value := range digestCases() {
		want, wantErr := digestReference(value)
		got, err := Digest(value)
		if got != want || (err == nil) != (wantErr == nil) {
			t.Errorf("%s: Digest = %q, %v; reference = %q, %v", name, got, err, want, wantErr)
		}
	}
}

func TestDigestMatchesDecodeAndReencodeOnGeneratedValues(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for i := range 3000 {
		value := digestValue(random, 0)
		want, wantErr := digestReference(value)
		got, err := Digest(value)
		if got != want || (err == nil) != (wantErr == nil) {
			body, _ := Encode(value)
			t.Fatalf("value %d %s: Digest = %q, %v; reference = %q, %v", i, body, got, err, want, wantErr)
		}
	}
}

var digestTexts = []string{"", "a", "b", "A", "ab", "a\"", "a\\", "\n", "\x01", "\u2028", "\u2029", "é", "￿", "😀", "<&>", "\x7f", "–", "a b", "zz"}

var digestRaw = []string{`"A"`, `"\/"`, `"\n"`, `"\u000a"`, `" "`, `1E2`, `-0`, `1.0`, ` [ 1 , "x" ] `, `{"b":1,"a":2}`, `{"a":1,"b":2}`, `{"a":1}`, `{"a\u0000":1,"a":2}`, `{}`, `[]`, `null`}

func digestValue(random *rand.Rand, depth int) any {
	text := func() string {
		return digestTexts[random.IntN(len(digestTexts))] + digestTexts[random.IntN(len(digestTexts))]
	}
	kind := random.IntN(10)
	if depth > 3 {
		kind %= 5
	}
	switch kind {
	case 0:
		return text()
	case 1:
		return json.Number([]string{"0", "-1", "1.0", "9007199254740993", "1e-7", "2.50"}[random.IntN(6)])
	case 2:
		return []any{nil, true, false, random.Float64(), random.Int64()}[random.IntN(5)]
	case 3:
		return json.RawMessage(digestRaw[random.IntN(len(digestRaw))])
	case 4:
		return digestPart{Zeta: text(), Alpha: random.IntN(3)}
	case 5, 6:
		object := Object{}
		for range random.IntN(6) {
			object[text()] = digestValue(random, depth+1)
		}
		return object
	case 7:
		items := make([]any, random.IntN(4))
		for i := range items {
			items[i] = digestValue(random, depth+1)
		}
		return items
	case 8:
		return digestEmbedded{Zulu: text(), Members: Object{text(): digestValue(random, depth+1)}}
	}
	return digestDocument{Name: text(), Extra: Object{text(): digestValue(random, depth+1)}, Raw: json.RawMessage(digestRaw[random.IntN(len(digestRaw))])}
}
