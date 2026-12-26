package gedcom

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

func TestReadLegacyVersionsAndEncodings(t *testing.T) {
	for _, tc := range []struct {
		name, version, charset, label string
		encode                        func(string) ([]byte, error)
	}{
		{"5.5 UTF8", "5.5", "UTF-8", "Éva😀 Example", func(s string) ([]byte, error) { return []byte(s), nil }},
		{"5.5.5 UTF8", "5.5.5", "UTF-8", "Éva😀 Example", func(s string) ([]byte, error) { return []byte(s), nil }},
		{"UTF16LE", "5.5.1", "UNICODE", "Éva😀 Example", func(s string) ([]byte, error) {
			return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(s))
		}},
		{"UTF16BE", "5.5.5", "UNICODE", "Éva😀 Example", func(s string) ([]byte, error) {
			return unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(s))
		}},
		// These Windows-1252 bytes also form valid UTF-8; CHAR determines decoding.
		{"Windows1252", "5.5.1", "ANSI", "Éva “Â©” Example", func(s string) ([]byte, error) { return charmap.Windows1252.NewEncoder().Bytes([]byte(s)) }},
		{"ANSEL", "5.5", "ANSEL", "Ésa Łøkkë Example", func(s string) ([]byte, error) {
			return []byte(strings.NewReplacer("É", "\xe2E", "Ł", "\xa1", "ø", "\xb2", "ë", "\xe8e").Replace(s)), nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			given := strings.TrimSuffix(tc.label, " Example")
			text := "0 HEAD\r\n1 GEDC\r\n2 VERS " + tc.version + "\r\n2 FORM LINEAGE-LINKED\r\n1 CHAR " + tc.charset + "\r\n0 @I1@ INDI\r\n1 NAME " + given + " /Example/\r\n0 TRLR\r\n"
			original, err := tc.encode(text)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Read(context.Background(), input(t, string(original)), collection.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			person, err := s.Get("person:@I1@")
			if err != nil || person.Label != tc.label || !s.Complete {
				t.Fatal(person, s.Diagnostics, err)
			}
			if s.Origin.Bytes != int64(len(original)) || s.Origin.SHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
				t.Fatal("input digest changed")
			}
		})
	}
}

func TestReadRejectsDamagedOrConflictingEncodings(t *testing.T) {
	document := func(version, charset, name string) string {
		return "0 HEAD\n1 GEDC\n2 VERS " + version + "\n1 CHAR " + charset + "\n0 @I1@ INDI\n1 NAME " + name + " /Example/\n0 TRLR\n"
	}
	utf16 := func(text string) []byte {
		out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	good16 := utf16(document("5.5.1", "UNICODE", "Éva"))
	cases := map[string][]byte{
		"UTF16 incomplete unit": append(bytes.Clone(good16), 0),
		"UTF16 unpaired high":   append(bytes.Clone(good16), 0, 0xd8),
		"UTF16 unpaired low":    append(bytes.Clone(good16), 0, 0xdc),
		"UTF16 missing BOM":     good16[2:],
		"UTF16 CHAR UTF8":       utf16(document("5.5.1", "UTF-8", "Éva")),
		"UTF8 CHAR UNICODE":     []byte(document("5.5.1", "UNICODE", "Éva")),
		"UTF8 invalid":          []byte(document("5.5.1", "UTF-8", "\xff")),
		"ASCII invalid":         []byte(document("5.5.1", "ASCII", "Éva")),
		"ANSI undefined byte":   []byte(document("5.5.1", "ANSI", "\x81")),
		"ANSI conflicting BOM":  []byte("\ufeff" + document("5.5.1", "ANSI", "Alex")),
		"GEDCOM7 UTF16":         utf16(document("7.0", "UNICODE", "Éva")),
		"GEDCOM7 ANSI":          []byte(document("7.0", "ANSI", "Alex")),
		"ANSEL undefined byte":  []byte(document("5.5", "ANSEL", "\xaf")),
		"ANSEL conflicting BOM": []byte("\ufeff" + document("5.5", "ANSEL", "Alex")),
		"GEDCOM7 ANSEL":         []byte(document("7.0", "ANSEL", "Alex")),
		"duplicate CHAR":        []byte(strings.Replace(document("5.5.1", "UTF-8", "Alex"), "1 CHAR UTF-8", "1 CHAR UTF-8\n1 CHAR ANSI", 1)),
	}
	for name, original := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Read(context.Background(), input(t, string(original)), collection.ReadOptions{}); err == nil {
				t.Fatal("accepted damaged or conflicting encoding")
			}
		})
	}
}

func TestDecodeANSEL(t *testing.T) {
	for _, tc := range []struct{ name, ansel, want string }{
		{"ASCII", "0 HEAD\r\n1 NAME Alex /Example/", "0 HEAD\r\n1 NAME Alex /Example/"},
		{"special characters", "\xa1\xa2\xa3\xa4\xa5\xa6\xb1\xb2\xb8\xb9\xba\xaa\xab\xc3\xc7\xc8", "ŁØĐÞÆŒłøı£ð®±©ß€"},
		{"GEDCOM extensions", "\xbe\xbf\xcd\xce\xcf", "□■eoß"},
		{"diacritic before base", "Ren\xe2e", "René"},
		{"stacked diacritics", "\xe8\xe5u \xe3\xf2a", "ǖ ậ"},
		{"diacritic on special character", "\xe2\xa2", "Ǿ"},
		{"no precomposed form", "\xfco\xfa\xfbo", "o\u0338o\uFE22\uFE23"},
		{"spacing diacritic", "\xe2 ", " \u0301"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeANSEL([]byte(tc.ansel))
			if err != nil || string(got) != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	for _, tc := range []struct{ name, ansel, want string }{
		{"undefined byte", "a\n\xaf", "undefined byte 0xAF on line 2"},
		{"control range", "\x8d", "undefined byte 0x8D on line 1"},
		{"unused GEDCOM diacritic", "\xfdo", "undefined byte 0xFD on line 1"},
		{"final byte", "\xff", "undefined byte 0xFF on line 1"},
		{"diacritic at end of line", "a\r\nb\xe2\r\n", "diacritic on line 2 has no base character"},
		{"diacritic at end of input", "a\rb\re\xe2", "diacritic on line 3 has no base character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := decodeANSEL([]byte(tc.ansel)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %q, %v; want error %q", got, err, tc.want)
			}
		})
	}
}

func TestReadGEDCOM7ExternalIdentities(t *testing.T) {
	for _, tc := range []struct {
		name, version, identity string
		want                    string
	}{
		{"registered PID", "7.0", "1 EXID test-123\n2 TYPE https://gedcom.io/exid-type/FamilySearch-PersonId\n", "familysearch/family-tree/TEST-123"},
		{"person URL prefix", "7.0", "1 EXID test-123\n2 TYPE https://www.familysearch.org/tree/person/details/\n", "familysearch/family-tree/TEST-123"},
		{"registered WikiTree authority", "7.0", "1 EXID Example-12\n2 TYPE https://www.wikitree.com/wiki/\n", "wikitree/shared/Example-12"},
		{"registered BillionGraves authority", "7.0", "1 EXID 12345\n2 TYPE https://www.billiongraves.com/grave/name/\n", "billiongraves/shared/12345"},
		{"unknown authority", "7.0", "1 EXID TEST-123\n2 TYPE https://example.org/person/\n", ""},
		{"missing authority", "7.0", "1 EXID TEST-123\n", ""},
		{"invalid PID", "7.0", "1 EXID invalid\n2 TYPE https://gedcom.io/exid-type/FamilySearch-PersonId\n", ""},
		{"duplicate authority", "7.0", "1 EXID TEST-123\n2 TYPE https://gedcom.io/exid-type/FamilySearch-PersonId\n2 TYPE https://example.org/person/\n", ""},
		{"legacy extension", "5.5.1", "1 EXID TEST-123\n2 TYPE https://gedcom.io/exid-type/FamilySearch-PersonId\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := integrationRead(t, tc.version, "0 @I1@ INDI\n1 NAME Alex /Example/\n"+tc.identity)
			person, err := s.Get("person:@I1@")
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != "" {
				if len(person.Identities) != 1 || person.Identities[0].Key() != tc.want || !s.Complete {
					t.Fatal(person, s.Diagnostics)
				}
			} else if len(person.Identities) != 0 || s.Complete || len(s.Diagnostics) == 0 {
				t.Fatal("unrecognized EXID was silently interpreted", person, s.Diagnostics)
			}
		})
	}
}

func TestGEDCOMBCBirthDoesNotMatchPositiveYear(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 BIRT\n2 DATE 44 BCE\n")
	people, err := s.People(context.Background(), collection.PeopleOptions{BirthYear: 44})
	if err != nil || len(people) != 0 {
		t.Fatal("BC birth matched a positive year", people, err)
	}
}

func TestGEDCOM7IdentityKeepsUnconvertedDescendantsVisible(t *testing.T) {
	s := integrationRead(t, "7.0", "0 @I1@ INDI\n1 NAME Alex /Example/\n1 EXID TEST-123\n2 TYPE https://gedcom.io/exid-type/FamilySearch-PersonId\n3 _DETAIL authority provenance\n2 _EVIDENCE retained identity evidence\n")
	person, err := s.Get("person:@I1@")
	if err != nil || len(person.Identities) != 1 || s.Complete {
		t.Fatal("recognized identity hid unconverted evidence", person, s.Diagnostics, err)
	}
	for _, path := range []string{"INDI.EXID.TYPE._DETAIL", "INDI.EXID._EVIDENCE"} {
		found := false
		for _, diagnostic := range s.Diagnostics {
			if diagnostic.Ref == person.Ref && diagnostic.Code == "unsupported_tag" && strings.Contains(diagnostic.Message, path) {
				found = true
			}
		}
		if !found {
			t.Fatal("missing identity descendant diagnostic", path, s.Diagnostics)
		}
	}
}
