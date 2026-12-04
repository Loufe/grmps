package audit

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

const (
	MaxLocatorBatch = 25
	findAGrave      = "Find a Grave memorial"
	familySearch    = "FamilySearch historical record"
	geneanet        = "Geneanet tree profile"
)

var (
	familySearchRecord = regexp.MustCompile(`(?i)^/(?:ark:/61903/1:1:|pal:/MM9\.1\.1/)([a-z0-9]+(?:-[a-z0-9]+)+)/?$`)
	findAGraveMemorial = regexp.MustCompile("(?i)^/memorial/([0-9]+)(?:/[^/]+)?/?$")
	geneanetTreePath   = regexp.MustCompile(`^/[a-zA-Z0-9_-]+/?$`)
	locatorHTTPURL     = regexp.MustCompile("(?i)" + auditHTTPURL.String())
)

// LocatorProposal cites an existing note as the provenance of a suggested
// page. The original snapshots bind the decision to what was actually read.
type LocatorProposal struct {
	Citation resource.RecordRef        `json:"citation"`
	Source   resource.RecordRef        `json:"source"`
	Note     resource.RecordRef        `json:"note"`
	Page     string                    `json:"page"`
	URL      string                    `json:"url"`
	Original resource.Object           `json:"-"`
	Guards   []resource.RecordSnapshot `json:"-"`
}

type LocatorException struct {
	Citation resource.RecordRef `json:"citation"`
	Reason   string             `json:"reason"`
}

// LocatorBatch reports all considered blank locators and retains the proof
// for at most one bounded batch of proposals.
type LocatorBatch struct {
	Transaction string              `json:"transaction"`
	Tree        string              `json:"-"`
	Scope       ReportScope         `json:"scope"`
	Source      *resource.RecordRef `json:"source,omitempty"`
	Findings    int                 `json:"findings"`
	Eligible    int                 `json:"eligible"`
	Pending     int                 `json:"pending"`
	Proposals   []LocatorProposal   `json:"proposals"`
	Exceptions  []LocatorException  `json:"exceptions"`
}

type locatorIdentity struct{ provider, id string }

// LocatorCandidates decides only blank-page findings from the requested
// scope using the same transaction-stable records as the audit report.
func (r *Reader) LocatorCandidates(ctx context.Context, options AuditOptions, limit int) (LocatorBatch, error) {
	if limit < 1 || limit > MaxLocatorBatch {
		return LocatorBatch{}, fault.InvalidInput(errors.New("locator batch size must be between 1 and 25"))
	}
	options.Rules = []string{string(RuleCitationLocatorEmpty)}
	options.Limit, options.Summary, options.ShowAccepted = 0, false, false
	report, findings, data, err := r.evidence(ctx, options)
	if err != nil {
		return LocatorBatch{}, err
	}
	batch := LocatorBatch{
		Transaction: report.Transaction, Tree: report.Tree.Str("id"), Scope: report.Scope, Findings: len(findings),
		Proposals: []LocatorProposal{}, Exceptions: []LocatorException{},
	}
	for _, finding := range findings {
		citation := data.get(resource.Citations, finding.Records[0].Handle)
		proposal, reason := data.locatorProposal(citation)
		if reason != "" {
			batch.Exceptions = append(batch.Exceptions, LocatorException{finding.Records[0].RecordRef, reason})
			continue
		}
		batch.Eligible++
		if batch.Source == nil {
			batch.Source = &proposal.Source
		}
		if proposal.Source.Handle == batch.Source.Handle && len(batch.Proposals) < limit {
			batch.Proposals = append(batch.Proposals, proposal)
		}
	}
	batch.Pending = batch.Eligible - len(batch.Proposals)
	return batch, nil
}

func (d *auditData) locatorProposal(citation resource.Object) (LocatorProposal, string) {
	var p LocatorProposal
	if citation == nil || strings.TrimSpace(citation.Str("page")) != "" {
		return p, "citation has no snapshot or already has a locator"
	}
	source := d.get(resource.Sources, citation.Str("source_handle"))
	if strings.TrimSpace(source.Str("title")) == "" {
		return p, "linked source or title missing"
	}
	if source["private"] == true {
		return p, "private source needs review"
	}
	if citation["private"] == true || len(resource.List(citation["attribute_list"])) != 0 {
		return p, "private citation or existing attributes need review"
	}
	p.Citation, p.Source = resource.RefOf(resource.Citations, citation), resource.RefOf(resource.Sources, source)
	p.Original = citation
	p.Guards = []resource.RecordSnapshot{{Type: resource.Sources, Record: source}}
	state := locatorWitnesses{}
	for _, handle := range resource.HandleValues(citation, "note_list") {
		note := d.get(resource.Notes, handle)
		if note == nil {
			return LocatorProposal{}, "linked note missing"
		}
		if note["private"] == true {
			return LocatorProposal{}, "private linked note needs review"
		}
		p.Guards = append(p.Guards, resource.RecordSnapshot{Type: resource.Notes, Record: note})
		state.inspect(note, source.Str("title"))
	}
	if reason := state.exception(); reason != "" {
		return LocatorProposal{}, reason
	}
	p.Note, p.URL = resource.RefOf(resource.Notes, state.note), state.url
	p.Page = state.identity.provider + " " + state.identity.id
	return p, ""
}

type locatorWitnesses struct {
	identity               locatorIdentity
	note                   resource.Object
	url                    string
	conflict, unrecognized bool
}

func (w *locatorWitnesses) inspect(note resource.Object, sourceTitle string) {
	styled := note.Obj("text")
	text := styled.Str("string")
	for _, span := range locatorHTTPURL.FindAllStringIndex(text, -1) {
		original := text[span[0]:span[1]]
		raw := strings.TrimRight(original, ".,;)]")
		key := providerLocator(raw)
		if key.provider == geneanet && raw != original {
			// Punctuation in a final name parameter can be part of the key.
			raw, key = original, providerLocator(original)
		}
		w.observe(key)
		if key != (locatorIdentity{}) && w.note == nil && noteType(note) == "source text" && matchesLocatorTitle(key.provider, sourceTitle, text[:span[0]]) {
			w.note, w.url = note, raw
		}
	}
	// Styled hyperlinks can contradict the visible URLs. A URL hidden
	// behind the note text cannot establish its collection heading.
	for _, tag := range resource.List(styled["tags"]) {
		if strings.EqualFold(tag.Str("name"), "link") {
			w.observe(providerLocator(tag.Str("value")))
		}
	}
}

func (w *locatorWitnesses) observe(key locatorIdentity) {
	switch {
	case key == (locatorIdentity{}):
		w.unrecognized = true
	case w.identity == (locatorIdentity{}):
		w.identity = key
	case key != w.identity:
		w.conflict = true
	}
}

func (w locatorWitnesses) exception() string {
	switch {
	case w.identity == (locatorIdentity{}) && w.unrecognized:
		return "other URL without supported record ID"
	case w.identity == (locatorIdentity{}):
		return "no record URL in linked notes"
	case w.conflict || w.unrecognized:
		return "competing URLs or identifiers"
	case w.note == nil:
		return "source text heading does not establish the collection"
	default:
		return ""
	}
}

// Restrict both the hostname and URL shape to a specific record or profile.
func providerLocator(raw string) locatorIdentity {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawPath != "" {
		return locatorIdentity{}
	}
	switch strings.TrimPrefix(strings.ToLower(parsed.Host), "www.") {
	case "familysearch.org":
		if m := familySearchRecord.FindStringSubmatch(parsed.Path); m != nil {
			return locatorIdentity{familySearch, strings.ToUpper(m[1])}
		}
	case "findagrave.com":
		if m := findAGraveMemorial.FindStringSubmatch(parsed.Path); m != nil {
			return locatorIdentity{findAGrave, m[1]}
		}
	case "gw.geneanet.org":
		return geneanetLocator(parsed)
	}
	return locatorIdentity{}
}

// GeneWeb identifies a person within a named tree by p, n and an occurrence
// number for homonyms. https://geneweb.tuxfamily.org/wiki/gwd
func geneanetLocator(parsed *url.URL) locatorIdentity {
	if parsed.Fragment != "" || !geneanetTreePath.MatchString(parsed.Path) {
		return locatorIdentity{}
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil || !geneanetName(query["p"]) || !geneanetName(query["n"]) {
		return locatorIdentity{}
	}
	if occurrence, hasOccurrence := query["oc"]; hasOccurrence {
		if len(query) != 3 || len(occurrence) != 1 {
			return locatorIdentity{}
		}
		if occurrence[0] != "" {
			value, err := strconv.ParseUint(occurrence[0], 10, 64)
			if err != nil {
				return locatorIdentity{}
			}
			query.Set("oc", strconv.FormatUint(value, 10))
		}
	} else if len(query) != 2 {
		return locatorIdentity{}
	}
	canonical := url.URL{Scheme: "https", Host: "gw.geneanet.org", Path: strings.TrimSuffix(parsed.Path, "/"), RawQuery: query.Encode()}
	return locatorIdentity{geneanet, canonical.String()}
}

func geneanetName(values []string) bool {
	return len(values) == 1 && strings.TrimSpace(values[0]) != "" && !strings.ContainsFunc(values[0], unicode.IsControl)
}

func locatorHeading(value string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " ")
}

func matchesLocatorTitle(provider, title, prefix string) bool {
	heading := strings.TrimSpace(prefix)
	if strings.ContainsAny(heading, "\r\n") {
		return false
	}
	title, heading = locatorHeading(title), locatorHeading(heading)
	if provider == findAGrave {
		if title == "find a grave canadian memorial pages and ancestry index" {
			return heading == "canada find a grave index 1600s current"
		}
		return strings.Contains(" "+title+" ", " find a grave ") && title == heading
	}
	if provider == geneanet {
		const collection = "geneanet community trees index"
		return title == collection && heading == collection
	}
	return title == heading
}
