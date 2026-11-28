// Package resource holds what every command knows about Gramps records: the
// record types, JSON handling that preserves unknown fields and exact numbers,
// and reference lookups by Gramps ID or handle.
package resource

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"strconv"
	"strings"

	"github.com/Loufe/grmps/internal/jsoninput"
)

// Object is a decoded JSON record. Commands keep records as objects so fields
// the CLI does not know about survive a read-modify-write. Nested objects use
// map[string]any, arrays use []any and numbers use json.Number. Decode and
// Clone establish this representation; record builders must produce it too.
type Object map[string]any

// Obj is a permissive display accessor. Mutations use ObjectField instead.
// It also reads an Object that a result builder stored without converting it.
func (o Object) Obj(key string) Object {
	switch value := o[key].(type) {
	case map[string]any:
		return value
	case Object:
		return value
	}
	return nil
}

// Str returns the string or number at key as text, or "".
func (o Object) Str(key string) string { return scalarText(o[key]) }

func scalarText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	}
	return ""
}

// JSONInt reads an integer from a decoded JSON number or numeric string.
func JSONInt(value any) (int, error) { return strconv.Atoi(scalarText(value)) }

// List is a permissive display accessor. Mutations use ObjectsField instead.
// Like Obj, it also reads Objects a result builder stored without converting.
func List(value any) []Object {
	if items, ok := value.([]Object); ok {
		return items
	}
	items, _ := value.([]any)
	var out []Object
	for _, item := range items {
		switch item := item.(type) {
		case map[string]any:
			out = append(out, item)
		case Object:
			out = append(out, item)
		}
	}
	return out
}

// ObjectField returns a borrowed object and whether the key exists. Present
// nulls and other non-object values are errors, distinguished from missing keys.
func (o Object) ObjectField(key string) (Object, bool, error) {
	value, found := o[key]
	if !found {
		return nil, false, nil
	}
	object, ok := value.(map[string]any)
	if !ok || object == nil {
		return nil, true, fmt.Errorf("%s must be an object (got %T)", key, value)
	}
	return object, true, nil
}

// ArrayField returns a borrowed array, rejecting present nulls and wrong shapes.
func (o Object) ArrayField(key string) ([]any, bool, error) {
	value, found := o[key]
	if !found {
		return nil, false, nil
	}
	items, ok := value.([]any)
	if !ok || items == nil {
		return nil, true, fmt.Errorf("%s must be a list (got %T)", key, value)
	}
	return items, true, nil
}

// ObjectsField validates every array entry; it never filters malformed entries.
func (o Object) ObjectsField(key string) ([]Object, bool, error) {
	items, found, err := o.ArrayField(key)
	if err != nil || !found {
		return nil, found, err
	}
	objects := make([]Object, len(items))
	for i, item := range items {
		object, ok := item.(map[string]any)
		if !ok || object == nil {
			return nil, true, fmt.Errorf("%s[%d] must be an object (got %T)", key, i, item)
		}
		objects[i] = object
	}
	return objects, true, nil
}

// parent walks a dotted path to the object holding its last field and returns
// that borrowed object with the field name. A missing ancestor gives a nil
// parent unless create adds it as an empty object; a present null or other
// non-object ancestor is an error.
func (o Object) parent(path string, create bool) (Object, string, error) {
	parts := strings.Split(path, ".")
	parent := o
	for _, part := range parts[:len(parts)-1] {
		next, found, err := parent.ObjectField(part)
		if err != nil {
			return nil, "", err
		}
		if !found {
			if !create {
				return nil, parts[len(parts)-1], nil
			}
			next = Object{}
			parent[part] = map[string]any(next)
		}
		parent = next
	}
	return parent, parts[len(parts)-1], nil
}

// HandlesField reads an owned copy of a handle list, rejecting present nulls,
// wrong shapes and entries that are not nonempty strings.
func (o Object) HandlesField(key string) ([]string, bool, error) {
	items, found, err := o.ArrayField(key)
	if err != nil || !found {
		return nil, found, err
	}
	handles := make([]string, len(items))
	for i, item := range items {
		handle, ok := item.(string)
		if !ok || handle == "" {
			return nil, true, fmt.Errorf("%s[%d] must be a nonempty handle", key, i)
		}
		handles[i] = handle
	}
	return handles, true, nil
}

// StringArray converts a builder's strings to an owned JSON array.
func StringArray(values []string) []any {
	if values == nil {
		return nil
	}
	items := make([]any, len(values))
	for i, value := range values {
		items[i] = value
	}
	return items
}

// EncodeText encodes a JSON value for a native string field or query
// parameter, without HTML escaping or a trailing newline.
func EncodeText(value any) (string, error) {
	body, err := Encode(value)
	return strings.TrimSuffix(string(body), "\n"), err
}

// encoding is encoding/json's behaviour, which every saved file and server record keeps, without HTML escaping and refusing duplicate member names. Through encoding/json/v2 it also honours the embed tag option, which composes a document from struct fields and the members of a raw or map value.
var encoding = jsonv2.JoinOptions(json.DefaultOptionsV1(), jsontext.EscapeForHTML(false), jsontext.AllowDuplicateNames(false))

// Encode writes JSON with a trailing newline: maps with sorted keys, structs in field declaration order.
func Encode(value any) ([]byte, error) {
	var out bytes.Buffer
	if err := jsonv2.MarshalWrite(&out, value, encoding); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// Digest is the lowercase hex SHA-256 of a value's canonical JSON: its Encode bytes with every object's members sorted, trailing newline included. A struct and the Object with the same members share a digest, so a document can change its Go type or field order without changing the review hashes, item selectors and audit keys compared across invocations.
func Digest(value any) (string, error) {
	body, err := Encode(value)
	if err != nil {
		return "", err
	}
	if !canonical(body) {
		var decoded any
		if err := jsoninput.Decode(body, &decoded); err != nil {
			return "", err
		}
		if body, err = Encode(decoded); err != nil {
			return "", err
		}
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}

// canonical reports whether Encode bytes are already the canonical JSON that decoding and encoding them again would write: every object's names ascending bytewise when unescaped, and every string escaped as Encode escapes it. Encode writes no whitespace but the final newline, and numbers and literals survive the round trip as written, so these are the only differences. Bytes that fail to decode are not canonical, which leaves their error to the round trip.
func canonical(body []byte) bool {
	decoder := jsontext.NewDecoder(bytes.NewBuffer(body), jsontext.AllowDuplicateNames(true))
	names := [][]byte{nil} // the last member name read at each depth
	for {
		depth := decoder.StackDepth()
		kind, length := decoder.StackIndex(depth)
		switch decoder.PeekKind() {
		case '{', '[', '}', ']':
			if _, err := decoder.ReadToken(); err != nil {
				return false
			}
			names = append(names[:depth+1], nil)
		default:
			value, err := decoder.ReadValue()
			if err != nil {
				return false
			}
			end := int(decoder.InputOffset())
			text, ok := canonicalString(body[end-len(value) : end])
			if !ok {
				return false
			}
			if kind == '{' && length%2 == 0 {
				if length > 0 && bytes.Compare(names[depth], text) >= 0 {
					return false
				}
				names[depth] = text
			}
		}
		if decoder.StackDepth() == 0 {
			return true
		}
	}
}

// canonicalString returns a decoded string's text and whether Encode would write it as it was read. A string without escapes is: Encode has already escaped every character it escapes, in raw strings too. Any other value is returned as it is.
func canonicalString(value []byte) ([]byte, bool) {
	if value[0] != '"' {
		return value, true
	}
	text := value[1 : len(value)-1]
	if bytes.IndexByte(text, '\\') < 0 {
		return text, true
	}
	text, err := jsontext.AppendUnquote(nil, value)
	if err != nil {
		return nil, false
	}
	quoted, err := jsonv2.Marshal(string(text), encoding)
	return text, err == nil && bytes.Equal(quoted, value)
}

// ObjectOf encodes a typed value and decodes it as an Object, keeping exact
// JSON numbers, for details that merge typed and arbitrary fields.
func ObjectOf(value any) (Object, error) {
	body, err := Encode(value)
	if err != nil {
		return nil, err
	}
	var out Object
	return out, jsoninput.Decode(body, &out)
}

// Clone owns every nested map and slice and keeps exact JSON numbers. Supported
// Go builder containers/numbers are normalized to the decoded representation.
func Clone(record Object) (Object, error) {
	if record == nil {
		return nil, nil
	}
	value, err := copyJSONValue(map[string]any(record), 0)
	if err != nil {
		return nil, err
	}
	return value.(map[string]any), nil
}
