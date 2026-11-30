package collection

import (
	"regexp"
	"strconv"
	"strings"
)

type DatePart struct {
	Sign     string `json:"sign_code"`
	Year     *int   `json:"year"`
	Month    *int   `json:"month"`
	Day      *int   `json:"day"`
	Flags    string `json:"flags_raw"`
	DualYear bool   `json:"dual_year,omitempty"`
}

// DateKind names a collection date's stored encoding.
type DateKind string

const (
	DateKindEmpty        DateKind = "empty"
	DateKindText         DateKind = "text"
	DateKindComponents   DateKind = "components"
	DateKindUnrecognized DateKind = "unrecognized"
	// DateKindGEDCOM keeps a GEDCOM date expression in Raw.
	DateKindGEDCOM DateKind = "gedcom"
	// DateKindGramps keeps a Gramps XML date in Raw and its dates.ParseDate
	// expression in Text.
	DateKindGramps DateKind = "gramps"
)

// Known reports a kind produced by a collection adapter.
func (k DateKind) Known() bool {
	switch k {
	case DateKindEmpty, DateKindText, DateKindComponents, DateKindUnrecognized, DateKindGEDCOM, DateKindGramps:
		return true
	}
	return false
}

// Date preserves native modifiers/calendar flags without claiming Gramps semantics.
type Date struct {
	Raw      string    `json:"raw"`
	Kind     DateKind  `json:"kind"`
	Text     string    `json:"text,omitempty"`
	Format   string    `json:"format_code,omitempty"`
	Modifier string    `json:"modifier_code,omitempty"`
	Calendar string    `json:"calendar,omitempty"`
	First    *DatePart `json:"first,omitempty"`
	Second   *DatePart `json:"second,omitempty"`
}

var nativeDate = regexp.MustCompile(`^([DR])(.)([+-])(\d{4})(\d{2})(\d{2})(..)([+-])(\d{4})(\d{2})(\d{2})(..)$`)

func DecodeDate(raw string) Date {
	d := Date{Raw: raw, Kind: DateKindUnrecognized}
	if raw == "" || raw == "." {
		d.Kind = DateKindEmpty
		return d
	}
	if strings.HasPrefix(raw, "T") {
		d.Kind = DateKindText
		d.Text = raw[1:]
		return d
	}
	m := nativeDate.FindStringSubmatch(raw)
	if m == nil {
		return d
	}
	part := func(sign, year, month, day, flags string) *DatePart {
		return &DatePart{Sign: sign, Year: dateNumber(year), Month: dateNumber(month), Day: dateNumber(day), Flags: flags}
	}
	d.Kind, d.Format, d.Modifier = DateKindComponents, m[1], m[2]
	d.First, d.Second = part(m[3], m[4], m[5], m[6], m[7]), part(m[8], m[9], m[10], m[11], m[12])
	return d
}
func dateNumber(s string) *int {
	n, _ := strconv.Atoi(s)
	if n == 0 {
		return nil
	}
	return &n
}
