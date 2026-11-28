package research

import (
	"context"
	"fmt"
	"slices"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/resource"
)

// Options selects research view sections, evidence expansion and limits.
type Options struct {
	Sections                    []string
	Evidence                    string
	LinkedLimit, HierarchyDepth int
	// NativeDates adds each date's native Gramps object as date_native.
	NativeDates bool
}

// EvidenceLevels lists the supported research evidence expansion levels.
func EvidenceLevels() []string { return []string{"none", "citations", "sources", "repositories"} }

func (o Options) Validate() error {
	for _, section := range o.Sections {
		if !knownResearchSection(section) {
			return fault.InvalidInput(fmt.Errorf("unknown research section %q", section))
		}
	}
	return nil
}
func (o Options) Has(section string) bool {
	return len(o.Sections) == 0 || slices.Contains(o.Sections, section)
}

// Reader renders research views over a shared lookup. It owns the view
// options and the incoming-reference cache its selections warm.
type Reader struct {
	*resource.Lookup
	view  Options
	links map[string][]resource.Reference
}

// NewReader validates options and wraps lookup for research views.
func NewReader(lookup *resource.Lookup, options Options) (*Reader, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return &Reader{Lookup: lookup, view: options}, nil
}
func (l *Reader) evidenceLevel() string {
	if l.view.Evidence == "" {
		return "repositories"
	}
	return l.view.Evidence
}

// includesSources reports whether evidence views expand citation sources.
func (l *Reader) includesSources() bool {
	level := l.evidenceLevel()
	return level == "sources" || level == "repositories"
}

// annotate reads the evidence and notes views of source.
// Evidence requires the evidence section and an expanding --evidence level.
func (l *Reader) annotate(ctx context.Context, source resource.Object) (Annotations, error) {
	return l.nestedSections(ctx, source, l.view.Has("evidence"))
}

func (l *Reader) viewRecord(record resource.Object) (resource.Object, error) {
	copy, err := resource.Clone(record)
	if err != nil {
		return nil, err
	}
	if !l.view.Has("notes") {
		delete(copy, "note_list")
	}
	if l.evidenceLevel() == "none" {
		delete(copy, "citation_list")
	}
	return copy, nil
}
