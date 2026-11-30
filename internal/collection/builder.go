package collection

import (
	"fmt"
	"slices"
)

// Limits caps the records and links an adapter decodes. When input size is
// bounded and output grows linearly with it, counts bound a read's memory
// without estimating heap sizes; they stop fan-out such as many owners
// sharing many targets.
type Limits struct{ Records, Links int }

// Builder decodes an adapter's graph into a snapshot. It indexes records as
// they are added, so decoders can resolve references before the final Index
// validates every link, and it keeps the first exceeded count limit.
type Builder struct {
	s      *Snapshot
	byRef  map[string]int
	limits Limits
	err    error
}

// NewBuilder builds into s, which has no records yet; adapters still fill its
// origin, schema and tables directly.
func NewBuilder(s *Snapshot, limits Limits) *Builder {
	return &Builder{s: s, byRef: map[string]int{}, limits: limits}
}

// Add appends a record and returns its reference. A duplicate reference keeps
// the first record for lookups and fails the final Index.
func (b *Builder) Add(r Record) string {
	if _, exists := b.byRef[r.Ref]; !exists {
		b.byRef[r.Ref] = len(b.s.Records)
	}
	b.s.Records = append(b.s.Records, r)
	if b.err == nil && len(b.s.Records) > b.limits.Records {
		b.err = fmt.Errorf("%s collection has more than %d records", b.s.Origin.Format, b.limits.Records)
	}
	return r.Ref
}

// Update applies f to an added record and reports whether the record exists.
// Records live in a slice that Add can move, so f must not add records and
// must not keep the pointer.
func (b *Builder) Update(ref string, f func(*Record)) bool {
	i, ok := b.byRef[ref]
	if ok {
		f(&b.s.Records[i])
	}
	return ok
}

// Lookup returns a copy of an added record; its Raw map stays shared.
func (b *Builder) Lookup(ref string) (Record, bool) {
	if i, ok := b.byRef[ref]; ok {
		return b.s.Records[i], true
	}
	return Record{}, false
}

func (b *Builder) Link(l Link) {
	b.s.Links = append(b.s.Links, l)
	if b.err == nil && len(b.s.Links) > b.limits.Links {
		b.err = fmt.Errorf("%s collection has more than %d links", b.s.Origin.Format, b.limits.Links)
	}
}

// Warn reports content the graph does not represent, so the snapshot is
// incomplete.
func (b *Builder) Warn(code, table, ref, message string) {
	b.s.report(Diagnostic{Severity: "warning", Code: code, Table: table, Ref: ref, Message: message})
}

// Err returns the first exceeded limit. Snapshot fails once it is set; GEDCOM
// and Gramps XML loops also stop early, while RootsMagic decoding is bounded
// by the native rows its read budget admitted.
func (b *Builder) Err() error { return b.err }

// Snapshot indexes the finished graph and labels each named person by its
// first primary name, otherwise its first name: the name an import makes
// primary.
func (b *Builder) Snapshot() (*Snapshot, error) {
	if b.err != nil {
		return nil, b.err
	}
	if err := b.s.Index(); err != nil {
		return nil, err
	}
	for i := range b.s.Records {
		person := &b.s.Records[i]
		if person.Kind != "person" {
			continue
		}
		names := b.s.Names(person.Ref)
		if len(names) == 0 {
			continue
		}
		label := names[0]
		if primary := slices.IndexFunc(names, func(name *Record) bool { return name.Name.Primary }); primary >= 0 {
			label = names[primary]
		}
		person.Label = NameLabel(label.Name)
	}
	return b.s, nil
}

// report appends a diagnostic that leaves the graph incomplete.
func (s *Snapshot) report(d Diagnostic) {
	s.Diagnostics = append(s.Diagnostics, d)
	s.Complete = false
}
