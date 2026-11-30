package resource

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
)

// Native media attribute names that the audit checks and its repairs write.
const (
	OriginalURLAttribute           = "Original URL"
	OriginalFilenameAttribute      = "Original filename"
	DateQualificationAttribute     = "Date qualification"
	ProvenanceAttribute            = "Provenance"
	RepresentedRecordDateAttribute = "Represented record date"
)

func ValidateOriginalURL(value string) error {
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || strings.ContainsAny(value, " \t\r\n") {
		return fault.InvalidInput(fmt.Errorf("original URL must be an absolute http(s) URL without credentials or whitespace"))
	}
	return nil
}

// SetOriginalURL changes only the selected native attribute. Retained privacy
// and unknown metadata survive; duplicate attributes are ambiguous.
func SetOriginalURL(record Object, value string) error {
	if err := ValidateOriginalURL(value); err != nil {
		return err
	}
	items, _, err := record.ObjectsField("attribute_list")
	if err != nil {
		return err
	}
	if value == "" && !slices.ContainsFunc(items, func(attr Object) bool { return AttributeType(attr) == OriginalURLAttribute }) {
		return nil
	}
	return SetAttribute(record, NewAttribute(Citations, OriginalURLAttribute, value))
}

// OriginalURLs returns every distinct nonempty original URL, so even a record
// with duplicate stored attributes can be inspected without hiding evidence.
func OriginalURLs(record Object) []string {
	urls := []string{}
	for _, attr := range List(record["attribute_list"]) {
		value := attr.Str("value")
		if AttributeType(attr) == OriginalURLAttribute && value != "" && !slices.Contains(urls, value) {
			urls = append(urls, value)
		}
	}
	return urls
}

func AddOriginalURLSummary(summary, record Object) {
	urls := OriginalURLs(record)
	if len(urls) == 1 {
		summary["original_url"] = urls[0]
	} else if len(urls) > 1 {
		summary["original_urls"] = urls
	}
}
