package resource

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Loufe/grmps/internal/fault"
)

// Native names come from Gramps StyledTextTagType, in the order produced by
// StyledText.serialize. Ranges are Unicode character offsets, starting at zero
// with an exclusive end.
var textStyleOrder = map[string]int{
	"bold": 0, "italic": 1, "underline": 2, "fontface": 3, "fontsize": 4,
	"fontcolor": 5, "highlight": 6, "superscript": 7, "link": 8,
	"strikethrough": 9, "subscript": 10,
}

// styledTag is one validated native StyledTextTag.
type styledTag struct {
	item   map[string]any
	name   string
	ranges [][2]int64
}

// parseStyledText checks the native StyledText shape: valid Unicode text and
// style objects with a name, a scalar value and nonempty integer ranges
// 0 <= START < END <= text length in Unicode characters.
func parseStyledText(text Object) ([]styledTag, error) {
	content, ok := text["string"].(string)
	if !ok || !utf8.ValidString(content) {
		return nil, fault.InvalidInput(fmt.Errorf("text.string must be valid Unicode text"))
	}
	items, ok := text["tags"].([]any)
	if text["tags"] != nil && !ok {
		return nil, fault.InvalidInput(fmt.Errorf("text.tags must be a style list"))
	}
	length := int64(utf8.RuneCountInString(content))
	tags := make([]styledTag, 0, len(items))
	for i, item := range items {
		tag, ok := item.(map[string]any)
		if !ok {
			return nil, fault.InvalidInput(fmt.Errorf("text.tags[%d] must be a style object", i))
		}
		name, ok := tag["name"].(string)
		if !ok || name == "" {
			return nil, fault.InvalidInput(fmt.Errorf("text.tags[%d].name needs a style name", i))
		}
		switch value := tag["value"].(type) {
		case nil, bool, string:
		case json.Number:
			if _, err := value.Int64(); err != nil {
				return nil, fault.InvalidInput(fmt.Errorf("text.tags[%d].value must be null, a boolean, an integer or a string", i))
			}
		default:
			return nil, fault.InvalidInput(fmt.Errorf("text.tags[%d].value must be null, a boolean, an integer or a string", i))
		}
		ranges, ok := tag["ranges"].([]any)
		if !ok || len(ranges) == 0 {
			return nil, fault.InvalidInput(fmt.Errorf("text.tags[%d].ranges needs character ranges", i))
		}
		parsed := styledTag{item: tag, name: name, ranges: make([][2]int64, len(ranges))}
		for j, item := range ranges {
			pair, ok := item.([]any)
			bounds := [2]int64{-1, -1}
			for k := 0; ok && len(pair) == 2 && k < 2; k++ {
				if number, ok := pair[k].(json.Number); ok {
					if value, err := number.Int64(); err == nil {
						bounds[k] = value
					}
				}
			}
			if !ok || len(pair) != 2 || bounds[0] < 0 || bounds[0] >= bounds[1] || bounds[1] > length {
				return nil, fault.InvalidInput(fmt.Errorf("text.tags[%d].ranges[%d] needs 0 <= START < END <= %d Unicode characters", i, j, length))
			}
			parsed.ranges[j] = bounds
		}
		tags = append(tags, parsed)
	}
	return tags, nil
}

// styleValue orders values as Python does for one style: booleans compare as
// integers. Values of different kinds, which Gramps does not produce for one
// style, are ordered by kind so the order stays total.
func styleValue(value any) (kind int, number int64, text string) {
	switch value := value.(type) {
	case bool:
		if value {
			return 1, 1, ""
		}
		return 1, 0, ""
	case json.Number:
		number, _ := value.Int64()
		return 1, number, ""
	case string:
		return 2, 0, value
	}
	return 0, 0, ""
}

// normalizeTextStyles validates the styles, then uses the order produced by
// StyledText.serialize, so database normalization does not turn a successful
// write into a false mismatch.
func normalizeTextStyles(text Object) error {
	tags, err := parseStyledText(text)
	if err != nil {
		return err
	}
	order := func(name string) int {
		if index, ok := textStyleOrder[name]; ok {
			return index
		}
		return -1
	}
	for i, tag := range tags {
		if name := strings.ToLower(tag.name); order(name) >= 0 {
			tags[i].name, tag.item["name"] = name, name
		}
	}
	slices.SortStableFunc(tags, func(a, b styledTag) int {
		if result := cmp.Compare(order(a.name), order(b.name)); result != 0 {
			return result
		}
		if result := cmp.Compare(a.name, b.name); result != 0 {
			return result
		}
		ak, an, as := styleValue(a.item["value"])
		bk, bn, bs := styleValue(b.item["value"])
		if result := cmp.Or(cmp.Compare(ak, bk), cmp.Compare(an, bn), cmp.Compare(as, bs)); result != 0 {
			return result
		}
		for i := range min(len(a.ranges), len(b.ranges)) {
			if result := cmp.Or(cmp.Compare(a.ranges[i][0], b.ranges[i][0]), cmp.Compare(a.ranges[i][1], b.ranges[i][1])); result != 0 {
				return result
			}
		}
		return cmp.Compare(len(a.ranges), len(b.ranges))
	})
	items, _ := text["tags"].([]any)
	for i, tag := range tags {
		items[i] = tag.item
	}
	return nil
}

// ParseTextStyle turns TYPE=START:END[=VALUE] into a native StyledTextTag.
func ParseTextStyle(text, assignment string) (Object, error) {
	return parseTextStyle(assignment, utf8.RuneCountInString(text))
}

// ValidateTextStyle checks syntax before the stored text is available.
func ValidateTextStyle(assignment string) error {
	_, err := parseTextStyle(assignment, -1)
	return err
}

func parseTextStyle(assignment string, length int) (Object, error) {
	kind, rest, ok := strings.Cut(assignment, "=")
	name := strings.ToLower(kind)
	_, known := textStyleOrder[name]
	if !ok || !known {
		return nil, fault.InvalidInput(fmt.Errorf("style %q needs TYPE=START:END[=VALUE]; unknown style %q", assignment, kind))
	}
	rangeText, valueText, hasValue := strings.Cut(rest, "=")
	startText, endText, ok := strings.Cut(rangeText, ":")
	start, startErr := strconv.Atoi(startText)
	end, endErr := strconv.Atoi(endText)
	if !ok || startErr != nil || endErr != nil || start < 0 || start >= end || length >= 0 && end > length {
		if length < 0 {
			return nil, fault.InvalidInput(fmt.Errorf("style %q needs 0 <= START < END", assignment))
		}
		return nil, fault.InvalidInput(fmt.Errorf("style %q needs 0 <= START < END <= %d Unicode characters", assignment, length))
	}
	var value any = json.Number("1")
	switch name {
	case "fontface", "fontcolor", "highlight", "link":
		if !hasValue || strings.TrimSpace(valueText) == "" {
			return nil, fault.InvalidInput(fmt.Errorf("%s style needs a nonempty value", kind))
		}
		value = valueText
	case "fontsize":
		size, err := strconv.Atoi(valueText)
		if !hasValue || err != nil || size <= 0 {
			return nil, fault.InvalidInput(fmt.Errorf("fontsize style needs a positive integer value"))
		}
		value = json.Number(strconv.Itoa(size))
	default:
		if hasValue {
			if valueText != "true" && valueText != "false" {
				return nil, fault.InvalidInput(fmt.Errorf("%s style value must be true or false", kind))
			}
			value = json.Number("0")
			if valueText == "true" {
				value = json.Number("1")
			}
		}
	}
	return Object{"name": name, "value": value, "ranges": []any{[]any{json.Number(strconv.Itoa(start)), json.Number(strconv.Itoa(end))}}}, nil
}

// ReflowStyledText moves Unicode style boundaries in an owned text object.
// At an insertion, a range ending there stays before the new text and a
// range starting there follows it. Callers discard the edit on any error.
func ReflowStyledText(text Object, content string, move func(offset int, end bool) (int, error)) error {
	tags, err := parseStyledText(text)
	if err != nil {
		return err
	}
	for _, tag := range tags {
		ranges, _ := tag.item["ranges"].([]any)
		for i, pair := range tag.ranges {
			start, err := move(int(pair[0]), false)
			if err != nil {
				return err
			}
			end, err := move(int(pair[1]), true)
			if err != nil {
				return err
			}
			if start >= end {
				return fault.InvalidInput(fmt.Errorf("edit would erase a %s range at %d:%d", tag.name, pair[0], pair[1]))
			}
			ranges[i] = []any{json.Number(strconv.Itoa(start)), json.Number(strconv.Itoa(end))}
		}
	}
	text["string"] = content
	return ValidateStyledText(text)
}

// ValidateStyledText validates the complete merged text when a caller edits
// it. Unknown stored style names and metadata survive; ranges must remain valid.
func ValidateStyledText(text Object) error {
	_, err := parseStyledText(text)
	return err
}
