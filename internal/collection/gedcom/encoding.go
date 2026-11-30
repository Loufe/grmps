package gedcom

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/unicode"
)

// Decode before parsing lines. CHAR is ASCII in every supported single-byte
// encoding.
func decodeInput(body []byte) ([]byte, string, error) {
	if bytes.HasPrefix(body, []byte{0xff, 0xfe}) || bytes.HasPrefix(body, []byte{0xfe, 0xff}) {
		return decodeUTF16(body)
	}
	if bytes.HasPrefix(body, []byte{'0', 0}) || bytes.HasPrefix(body, []byte{0, '0'}) {
		return nil, "", fmt.Errorf("GEDCOM UTF-16 requires a byte order mark")
	}
	text := bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf})
	declared := headerCharset(text)
	if (declared == "ANSI" || declared == "ANSEL") && len(text) != len(body) {
		return nil, "", fmt.Errorf("GEDCOM UTF-8 byte order mark conflicts with CHAR %s", declared)
	}
	if declared == "ANSEL" {
		decoded, err := decodeANSEL(text)
		return decoded, "ANSEL", err
	}
	if declared == "ANSI" {
		for _, value := range text {
			if charmap.Windows1252.DecodeByte(value) == utf8.RuneError {
				return nil, "", fmt.Errorf("undefined byte in GEDCOM Windows-1252 input")
			}
		}
		decoded, err := charmap.Windows1252.NewDecoder().Bytes(text)
		return decoded, "ANSI", err
	}
	if !utf8.Valid(text) {
		return nil, "", fmt.Errorf("invalid GEDCOM UTF-8 input; declare CHAR ANSI for Windows-1252 or CHAR ANSEL")
	}
	return text, "UTF-8", nil
}

// decodeUTF16 converts BOM-marked UTF-16.
func decodeUTF16(body []byte) ([]byte, string, error) {
	var order binary.ByteOrder = binary.BigEndian
	endian := unicode.BigEndian
	if body[0] == 0xff {
		order, endian = binary.LittleEndian, unicode.LittleEndian
	}
	if len(body)%2 != 0 {
		return nil, "", fmt.Errorf("malformed GEDCOM UTF-16: incomplete code unit")
	}
	// x/text replaces unpaired surrogates. Reject those first, so conversion
	// never silently changes evidence (a literal U+FFFD remains valid).
	for i := 2; i < len(body); i += 2 {
		value := order.Uint16(body[i : i+2])
		if value >= 0xd800 && value <= 0xdbff {
			if i+3 >= len(body) {
				return nil, "", fmt.Errorf("malformed GEDCOM UTF-16: unpaired surrogate")
			}
			next := order.Uint16(body[i+2 : i+4])
			if next < 0xdc00 || next > 0xdfff {
				return nil, "", fmt.Errorf("malformed GEDCOM UTF-16: unpaired surrogate")
			}
			i += 2
		} else if value >= 0xdc00 && value <= 0xdfff {
			return nil, "", fmt.Errorf("malformed GEDCOM UTF-16: unpaired surrogate")
		}
	}
	decoded, err := unicode.UTF16(endian, unicode.ExpectBOM).NewDecoder().Bytes(body)
	return decoded, "UNICODE", err
}

func headerCharset(body []byte) string {
	first := true
	for len(body) > 0 {
		end := bytes.IndexAny(body, "\r\n")
		if end < 0 {
			end = len(body)
		}
		line := bytes.TrimSpace(body[:end])
		body = body[end:]
		body = bytes.TrimLeft(body, "\r\n")
		if len(line) == 0 {
			continue
		}
		fields := bytes.Fields(line)
		if len(fields) >= 2 && bytes.Equal(fields[0], []byte("0")) {
			if !first {
				break
			}
			first = false
		}
		if len(fields) == 3 && bytes.Equal(fields[0], []byte("1")) && bytes.Equal(fields[1], []byte("CHAR")) {
			return string(fields[2])
		}
	}
	return ""
}

func validateEncoding(charset, encoding string, major int, text []byte) error {
	if major == 7 && encoding != "UTF-8" {
		return fmt.Errorf("GEDCOM 7 requires UTF-8 encoding")
	}
	switch charset {
	case "":
	case "UTF-8", "ASCII":
		if encoding != "UTF-8" {
			return fmt.Errorf("GEDCOM CHAR %s conflicts with %s input", charset, encoding)
		}
		if charset == "ASCII" {
			for _, value := range text {
				if value > 127 {
					return fmt.Errorf("non-ASCII character in GEDCOM CHAR ASCII input")
				}
			}
		}
	case "UNICODE", "ANSI", "ANSEL":
		if charset != encoding {
			return fmt.Errorf("GEDCOM CHAR %s conflicts with %s input", charset, encoding)
		}
	default:
		return fmt.Errorf("unsupported GEDCOM CHAR %q; use UTF-8, ASCII, UNICODE, ANSI or ANSEL", charset)
	}
	return nil
}
