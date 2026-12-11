package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/fault"
	"github.com/Loufe/grmps/internal/gramps"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/observe"
)

// Get fetches one record by Gramps ID or handle. Explicit id: and handle:
// references are strict; bare nonhexadecimal references try ID before handle.
// Tags also accept exact name:NAME references. query adds read options such as
// profile or extend.
func Get(ctx context.Context, client *gramps.Client, t Type, ref string, query url.Values) (json.RawMessage, error) {
	key, err := referenceKey(t, ref)
	if err != nil {
		return nil, err
	}
	if key.mode == referenceTagName {
		tag, err := NewLookup(client).Find(ctx, t, ref)
		if err != nil {
			return nil, err
		}
		if len(query) == 0 {
			return Encode(tag)
		}
		key = lookupKey{t, referenceHandle, tag.Str("handle")}
	}
	if key.mode == referenceAlias {
		return nil, fmt.Errorf("unresolved planned %s reference %s", t.Singular, ref)
	}
	return getByKey(ctx, client, key, query)
}

func getByKey(ctx context.Context, client *gramps.Client, key lookupKey, query url.Values) (json.RawMessage, error) {
	t := key.kind
	if key.mode == referenceHandle {
		resp, err := client.Get(ctx, t.Name+"/"+url.PathEscape(key.value), query)
		if IsNotFound(err) {
			return nil, fmt.Errorf("no %s with handle %q: %w", t.Singular, key.value, err)
		}
		if err != nil {
			return nil, err
		}
		return resp.Body, nil
	}
	ref := key.value
	if t.HasIDs() {
		byID := maps.Clone(query)
		if byID == nil {
			byID = url.Values{}
		}
		byID.Set("gramps_id", ref)
		resp, err := client.Get(ctx, t.Name+"/", byID)
		if err != nil && !IsNotFound(err) {
			return nil, err
		}
		var records []json.RawMessage
		if err == nil && jsoninput.Decode(resp.Body, &records) != nil {
			return nil, errors.New("expected a JSON array from the Gramps ID lookup")
		}
		switch len(records) {
		case 0:
		case 1:
			return records[0], nil
		default:
			return nil, fault.Ambiguous(fmt.Errorf("multiple %s records with Gramps ID %q", t.Singular, ref))
		}
		if key.mode == referenceID {
			return nil, fmt.Errorf("no %s with Gramps ID %q: %w", t.Singular, ref, errMissingID)
		}
	}
	resp, err := client.Get(ctx, t.Name+"/"+url.PathEscape(ref), query)
	if IsNotFound(err) {
		if !t.HasIDs() {
			return nil, fmt.Errorf("no %s with handle %q: %w", t.Singular, ref, err)
		}
		return nil, fmt.Errorf("no %s with Gramps ID or handle %q: %w", t.Singular, ref, err)
	}
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Stored reads a record fresh by handle, avoiding the asynchronously updated
// search index and any cached copy.
func Stored(ctx context.Context, client *gramps.Client, t Type, handle string) (Object, error) {
	version, err := StoredVersion(ctx, client, t, handle)
	return version.Record, err
}

// Version is a record read fresh with the server's validator for it.
type Version struct {
	Record Object
	// ETag is the validator a PUT sends as If-Match; the server refuses the
	// update with 412 once the stored record differs. Every GET serves an
	// ETag (api/resources/emit.py:88-93, api/cache.py:173-184), but only one
	// without query arguments serves the record hash the PUT compares
	// (api/resources/base.py:337-338,380-383).
	ETag string
}

// StoredVersion reads a record fresh like Stored, with its ETag.
func StoredVersion(ctx context.Context, client *gramps.Client, t Type, handle string) (Version, error) {
	response, err := client.Do(ctx, gramps.Request{Method: http.MethodGet, Path: t.Name + "/" + url.PathEscape(handle), Uncompressed: true})
	if err != nil {
		return Version{}, err
	}
	record, err := DecodeJSON[Object](response.Body, "expected a JSON record")
	if err != nil {
		return Version{}, err
	}
	return Version{Record: record, ETag: response.Header.Get("ETag")}, nil
}

// ReadJSON reads one GET response as T. Request errors are returned unchanged.
func ReadJSON[T any](ctx context.Context, client *gramps.Client, path string, query url.Values, invalid string) (T, error) {
	response, err := client.Get(ctx, path, query)
	if err != nil {
		return *new(T), err
	}
	return DecodeJSON[T](response.Body, invalid)
}

// DecodeJSON decodes a server response with exact numbers, refusing malformed
// JSON and null with the invalid message.
func DecodeJSON[T any](body []byte, invalid string) (T, error) {
	var value *T
	if jsoninput.Decode(body, &value) != nil || value == nil {
		return *new(T), errors.New(invalid)
	}
	return *value, nil
}

var errMissingID = errors.New("exact ID not found")

// IsNotFound reports a missing exact ID or an HTTP 404 from the server.
func IsNotFound(err error) bool {
	var apiErr *gramps.APIError
	return errors.Is(err, errMissingID) || errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// Lookup resolves references named on the command line, reading each record
// once per command. Every reference is resolved before anything is written,
// so a mistyped one changes nothing.
type Lookup struct {
	client         *gramps.Client
	found          map[lookupKey]Object
	recordKeys     map[lookupKey][]lookupKey // handle key -> every key ever bound to that record
	overlays       map[lookupKey]bool        // handle keys of remembered planned overlays
	identityOwners *IdentityIndex            // loaded once; includes planned person overlays
	tagNames       map[string][]Object
	reads          map[string]RecordSnapshot // immutable originals, only for saved planning
	backlinks      bool
}

// User references, native handles and planned aliases have distinct meanings,
// even when their strings happen to match.
type referenceMode uint8

const (
	referenceAutomatic referenceMode = iota
	referenceID
	referenceHandle
	referenceAlias
	referenceTagName
)

type lookupKey struct {
	kind  Type
	mode  referenceMode
	value string
}

func referenceKey(kind Type, ref string) (lookupKey, error) {
	key := lookupKey{kind: kind, mode: referenceAutomatic, value: ref}
	switch {
	case kind == Tags && strings.HasPrefix(ref, "name:"):
		key.mode, key.value = referenceTagName, strings.TrimPrefix(ref, "name:")
		if strings.TrimSpace(key.value) == "" {
			return key, fault.InvalidInput(errors.New("tag name is empty"))
		}
		// Names are matched locally, never inserted into an API path.
		return key, nil
	case strings.HasPrefix(ref, "id:"):
		key.mode, key.value = referenceID, strings.TrimPrefix(ref, "id:")
		if !kind.HasIDs() {
			return key, fault.InvalidInput(fmt.Errorf("%s records have no Gramps IDs", kind.Singular))
		}
	case strings.HasPrefix(ref, "$"):
		key.mode = referenceAlias
		if ref == "$" {
			return key, fault.InvalidInput(fmt.Errorf("empty planned %s reference", kind.Singular))
		}
	default:
		if handle, direct := HandleReference(ref); direct {
			key.mode, key.value = referenceHandle, handle
		} else if !kind.HasIDs() {
			key.mode = referenceHandle
		}
	}
	if !PathSegment(key.value, "") {
		return key, fault.InvalidInput(fmt.Errorf("invalid %s reference %q", kind.Singular, ref))
	}
	return key, nil
}

type RecordSnapshot struct {
	Type   Type   `json:"type"`
	Record Object `json:"record"`
}

// NewLookup returns an empty lookup that reads through client.
func NewLookup(client *gramps.Client) *Lookup {
	return &Lookup{client: client, found: map[lookupKey]Object{}}
}

// IncludeBacklinks requests authoritative native backlink metadata on every
// full read. Configure an empty read lookup before resolving any records.
func (l *Lookup) IncludeBacklinks() error {
	if len(l.found) != 0 {
		return errors.New("configure backlinks before reading records")
	}
	l.backlinks = true
	return nil
}

func (l *Lookup) readQuery() url.Values {
	if l.backlinks {
		return url.Values{"backlinks": {"true"}}
	}
	return nil
}

// NewPlanningLookup retains original reads separately from planned overlays.
// Ordinary lookups avoid this extra storage.
func NewPlanningLookup(client *gramps.Client) *Lookup {
	lookup := NewLookup(client)
	lookup.reads = map[string]RecordSnapshot{}
	return lookup
}

func (l *Lookup) rememberRead(key lookupKey, record Object) error {
	kind := key.kind
	if l.backlinks {
		if _, err := backlinkReferences(kind, record); err != nil {
			return err
		}
	}
	if l.reads != nil {
		key := kind.Name + "/" + record.Str("handle")
		if _, exists := l.reads[key]; !exists {
			copy, err := Clone(record)
			if err != nil {
				return err
			}
			l.reads[key] = RecordSnapshot{Type: kind, Record: copy}
		}
	}
	// The decoder owns read records; callers receive clones from Find.
	l.store(key, record)
	l.store(lookupKey{kind, referenceHandle, record.Str("handle")}, record)
	if id := record.Str("gramps_id"); id != "" {
		l.store(lookupKey{kind, referenceID, id}, record)
	}
	return nil
}

// store binds a reference key to a record and indexes it by that record, so
// overlays update their keys without scanning the whole cache.
func (l *Lookup) store(key lookupKey, record Object) {
	l.found[key] = record
	owner := lookupKey{key.kind, referenceHandle, record.Str("handle")}
	if l.recordKeys == nil {
		l.recordKeys = map[lookupKey][]lookupKey{}
	}
	if !slices.Contains(l.recordKeys[owner], key) {
		l.recordKeys[owner] = append(l.recordKeys[owner], key)
	}
}

// Originals returns owned original snapshots in a stable order.
func (l *Lookup) Originals() ([]RecordSnapshot, error) {
	out := []RecordSnapshot{}
	for _, key := range slices.Sorted(maps.Keys(l.reads)) {
		original := l.reads[key]
		copy, err := Clone(original.Record)
		if err != nil {
			return nil, err
		}
		out = append(out, RecordSnapshot{Type: original.Type, Record: copy})
	}
	return out, nil
}

// Remember registers an owned planned overlay under its native identifiers.
func (l *Lookup) Remember(kind Type, record Object) error {
	if _, err := referenceKey(kind, "handle:"+record.Str("handle")); err != nil {
		return err
	}
	copy, err := Clone(record)
	if err != nil {
		return err
	}
	if kind == Tags && l.tagNames != nil {
		name := copy.Str("name")
		for oldName, oldItems := range l.tagNames {
			l.tagNames[oldName] = slices.DeleteFunc(oldItems, func(item Object) bool { return item.Str("handle") == copy.Str("handle") })
		}
		l.tagNames[name] = append(l.tagNames[name], copy)
	}
	if kind == People && l.identityOwners != nil {
		l.identityOwners.replace(copy)
	}
	handleKey := lookupKey{kind, referenceHandle, copy.Str("handle")}
	for _, key := range slices.Clone(l.recordKeys[handleKey]) {
		previous := l.found[key]
		if previous == nil || previous.Str("handle") != copy.Str("handle") {
			continue
		}
		if previous.Str("gramps_id") != copy.Str("gramps_id") && (key.mode == referenceID || key.mode == referenceAutomatic && key.value == previous.Str("gramps_id")) {
			delete(l.found, key)
			continue
		}
		l.found[key] = copy
	}
	l.store(handleKey, copy)
	if id := copy.Str("gramps_id"); id != "" {
		l.store(lookupKey{kind, referenceID, id}, copy)
	}
	if l.overlays == nil {
		l.overlays = map[lookupKey]bool{}
	}
	l.overlays[handleKey] = true
	return nil
}

// withOverlays replaces native collection records by their remembered planned
// overlays and appends planned records the server does not have yet, so an
// index built after planning began agrees with Find.
func (l *Lookup) withOverlays(kind Type, records []Object) []Object {
	out := make([]Object, 0, len(records))
	seen := map[string]bool{}
	for _, record := range records {
		key := lookupKey{kind, referenceHandle, record.Str("handle")}
		seen[key.value] = true
		if l.overlays[key] {
			record = l.found[key]
		}
		out = append(out, record)
	}
	planned := []string{}
	for key := range l.overlays {
		if key.kind == kind && !seen[key.value] {
			planned = append(planned, key.value)
		}
	}
	slices.Sort(planned)
	for _, handle := range planned {
		out = append(out, l.found[lookupKey{kind, referenceHandle, handle}])
	}
	return out
}

// RememberAlias binds a $KEY to a planned overlay without creating an ID or
// handle alias. Later overlays of that record update its planned aliases too.
func (l *Lookup) RememberAlias(kind Type, alias string, record Object) error {
	key, err := referenceKey(kind, alias)
	if err != nil {
		return err
	}
	if key.mode != referenceAlias {
		return errors.New("planned aliases must start with $")
	}
	if previous := l.found[key]; previous != nil && previous.Str("handle") != record.Str("handle") {
		return fmt.Errorf("planned %s alias %s already belongs to another record", kind.Singular, alias)
	}
	if err := l.Remember(kind, record); err != nil {
		return err
	}
	l.store(key, l.found[lookupKey{kind, referenceHandle, record.Str("handle")}])
	return nil
}

// Find returns a copy of the record with this Gramps ID, handle or exact tag name.
func (l *Lookup) Find(ctx context.Context, t Type, ref string) (Object, error) {
	return cloneLookupRecord(l.borrow(ctx, t, ref))
}

func cloneLookupRecord(record Object, err error) (Object, error) {
	if err != nil {
		return nil, err
	}
	return Clone(record)
}

// borrow resolves a reference and returns the lookup's own read-only record.
func (l *Lookup) borrow(ctx context.Context, t Type, ref string) (Object, error) {
	key, err := referenceKey(t, ref)
	if err != nil {
		return nil, err
	}
	if key.mode == referenceTagName {
		record, err := l.borrowTagByName(ctx, key.value)
		if err != nil {
			return nil, err
		}
		if record == nil {
			return nil, fmt.Errorf("no tag named %q", key.value)
		}
		return record, nil
	}
	return l.borrowKey(ctx, key, ref, false)
}

func (l *Lookup) borrowKey(ctx context.Context, key lookupKey, ref string, strictHandle bool) (Object, error) {
	kind := key.kind
	if record := l.cached(key); record != nil {
		observe.Emit(ctx, observe.Event{Kind: "cache_hit", Message: "cache_hit " + kind.Name})
		return record, nil
	}
	if key.mode == referenceAlias {
		return nil, fmt.Errorf("unresolved planned %s reference %s", kind.Singular, ref)
	}
	observe.Emit(ctx, observe.Event{Kind: "cache_miss", Message: "cache_miss " + kind.Name})
	requested := key
	var cachedHandle Object
	if key.mode == referenceAutomatic {
		cachedHandle = l.found[lookupKey{kind, referenceHandle, key.value}]
		if cachedHandle != nil {
			// A cached handle can still be another record's ID. Check the ID first.
			requested.mode = referenceID
		}
	}
	raw, err := getByKey(ctx, l.client, requested, l.readQuery())
	if cachedHandle != nil && IsNotFound(err) {
		l.store(key, cachedHandle)
		return cachedHandle, nil
	}
	if err != nil {
		return nil, err
	}
	var record Object
	decoded := jsoninput.Decode(raw, &record) == nil && record != nil
	if strictHandle {
		if !decoded {
			return nil, errors.New("expected a JSON record")
		}
		if record.Str("handle") != key.value {
			return nil, fmt.Errorf("native %s returned a different handle", kind.Singular)
		}
	} else if !decoded || record.Str("handle") == "" {
		return nil, fmt.Errorf("unexpected %s record for %s", kind.Singular, ref)
	}
	if err := l.rememberRead(key, record); err != nil {
		return nil, err
	}
	return record, nil
}

// ResolveRecords batches the lookup, then returns its records in reference order, including repeats.
func (l *Lookup) ResolveRecords(ctx context.Context, kind Type, refs []string) ([]Object, error) {
	if err := l.Resolve(ctx, kind, refs); err != nil {
		return nil, err
	}
	records := make([]Object, 0, len(refs))
	for _, ref := range refs {
		record, err := l.Find(ctx, kind, ref)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func (l *Lookup) cached(key lookupKey) Object {
	if key.mode == referenceAutomatic {
		if record := l.found[lookupKey{key.kind, referenceID, key.value}]; record != nil {
			return record
		}
	}
	return l.found[key]
}

// Handles resolves IDs or handles to distinct handles, in order. A missing
// reference is an error, never a new record.
func (l *Lookup) Handles(ctx context.Context, t Type, refs []string) ([]string, error) {
	if err := l.Resolve(ctx, t, refs); err != nil {
		return nil, err
	}
	return l.resolvedHandles(ctx, t, refs)
}

func (l *Lookup) resolvedHandles(ctx context.Context, t Type, refs []string) ([]string, error) {
	handles := []string{}
	seen := map[string]bool{}
	for _, ref := range refs {
		record, err := l.borrow(ctx, t, ref)
		if err != nil {
			return nil, err
		}
		if handle := record.Str("handle"); !seen[handle] {
			handles = append(handles, handle)
			seen[handle] = true
		}
	}
	return handles, nil
}

// ParseTarget validates a reference written as TYPE:ID, e.g. person:I0001.
func ParseTarget(ref string) (Type, string, error) {
	t, id, ok := splitTarget(ref)
	if !ok {
		return Type{}, "", fmt.Errorf("%q must be TYPE:ID, e.g. person:I0001 or citation:C0002", ref)
	}
	if _, err := referenceKey(t, id); err != nil {
		return Type{}, "", err
	}
	return t, id, nil
}

// ParseSubject validates a subject written as TYPE:ID[/PATH], e.g.
// person:I0001/primary_name.citation_list. Its reference is checked like
// ParseTarget's; the path is empty when the subject names none, and callers
// check it against their own lists.
func ParseSubject(subject string) (Type, string, string, error) {
	identity, path, hasPath := strings.Cut(subject, "/")
	t, id, ok := splitTarget(identity)
	if !ok || hasPath && path == "" {
		return Type{}, "", "", fmt.Errorf("subject %q must be TYPE:ID[/PATH], e.g. person:I0001 or person:I0001/primary_name.citation_list", subject)
	}
	if _, err := referenceKey(t, id); err != nil {
		return Type{}, "", "", err
	}
	return t, id, path, nil
}

func splitTarget(ref string) (Type, string, bool) {
	kind, id, ok := strings.Cut(ref, ":")
	t, found := Find(kind)
	return t, id, ok && found && id != ""
}

// Target resolves a reference written as TYPE:ID, e.g. person:I0001.
func (l *Lookup) Target(ctx context.Context, ref string) (Type, Object, error) {
	t, id, err := ParseTarget(ref)
	if err != nil {
		return Type{}, nil, err
	}
	record, err := l.Find(ctx, t, id)
	return t, record, err
}

// Batch fills the lookup with native handle reads in bounded requests. Missing,
// duplicate or unrequested records are errors, never incomplete silent output.
func (l *Lookup) Batch(ctx context.Context, kind Type, handles []string) error {
	missing := []string{}
	seen := map[string]bool{}
	for _, handle := range handles {
		if handle == "" {
			continue
		}
		if !PathSegment(handle, ",") {
			return fmt.Errorf("invalid batch handle %q", handle)
		}
		if !seen[handle] && l.found[lookupKey{kind, referenceHandle, handle}] == nil {
			missing = append(missing, handle)
			seen[handle] = true
		}
	}
	for chunk := range slices.Chunk(missing, 64) {
		records, err := readHandleChunk(ctx, l.client, kind, chunk, l.readQuery(), "Read %d %s handles in a batch")
		if err != nil {
			return err
		}
		for _, handle := range chunk {
			record := records[handle]
			if record == nil {
				return fmt.Errorf("batch omitted %s %s; it may be missing or private", kind.Singular, handle)
			}
			if err := l.rememberRead(lookupKey{kind, referenceHandle, handle}, record); err != nil {
				return err
			}
		}
	}
	return nil
}

// TagByName indexes exact names once and rejects duplicate owners. A missing
// tag is nil so composed workflows can plan one creation and reuse its handle.
func (l *Lookup) TagByName(ctx context.Context, name string) (Object, error) {
	return cloneLookupRecord(l.borrowTagByName(ctx, name))
}

func (l *Lookup) borrowTagByName(ctx context.Context, name string) (Object, error) {
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("tag name is empty")
	}
	if l.tagNames == nil {
		query := l.readQuery()
		if query == nil {
			query = url.Values{}
		}
		result, err := ReadCollection(ctx, l.client, "tags/", query, 1000)
		if err != nil {
			return nil, err
		}
		l.tagNames = map[string][]Object{}
		for _, tag := range l.withOverlays(Tags, result.Records) {
			l.tagNames[tag.Str("name")] = append(l.tagNames[tag.Str("name")], tag)
		}
	}
	items := l.tagNames[name]
	if len(items) > 1 {
		return nil, fault.Ambiguous(fmt.Errorf("multiple tags named %s", name))
	}
	if len(items) == 0 {
		return nil, nil
	}
	key, err := referenceKey(Tags, "handle:"+items[0].Str("handle"))
	if err != nil {
		return nil, err
	}
	// A planned tag is not a native read and must not become an original.
	if !l.overlays[key] {
		if err := l.rememberRead(key, items[0]); err != nil {
			return nil, err
		}
	}
	return items[0], nil
}

var nativeHandle = regexp.MustCompile(`^[0-9a-f]{16,32}$`)

// HandleReference recognizes native hexadecimal handles and explicit handle:
// references. Use id: to disambiguate a hexadecimal custom Gramps ID.
func HandleReference(ref string) (string, bool) {
	if handle, ok := strings.CutPrefix(ref, "handle:"); ok {
		return handle, true
	}
	return ref, nativeHandle.MatchString(ref)
}

// ByHandle reads a known native link directly and shares the command cache.
func (l *Lookup) ByHandle(ctx context.Context, kind Type, handle string) (Object, error) {
	return cloneLookupRecord(l.BorrowByHandle(ctx, kind, handle))
}

// BorrowByHandle reads like ByHandle but returns the lookup's own record for
// read-only traversal. Never modify it or place it in a result.
func (l *Lookup) BorrowByHandle(ctx context.Context, kind Type, handle string) (Object, error) {
	if !PathSegment(handle, ",") {
		return nil, fmt.Errorf("invalid %s handle %q", kind.Singular, handle)
	}
	return l.borrowKey(ctx, lookupKey{kind, referenceHandle, handle}, handle, true)
}

// Resolve groups handle reads and larger exact ID selections. Query projections
// resolve identities only; the cache and planning originals hold full records.
func (l *Lookup) Resolve(ctx context.Context, kind Type, refs []string) error {
	handles := []string{}
	ids := []string{}
	seenIDs := map[string]bool{}
	for _, ref := range refs {
		key, err := referenceKey(kind, ref)
		if err != nil {
			return err
		}
		if l.cached(key) != nil {
			continue
		}
		if key.mode == referenceHandle {
			handles = append(handles, key.value)
		} else if (key.mode == referenceID || key.mode == referenceAutomatic) && !seenIDs[key.value] {
			ids = append(ids, key.value)
			seenIDs[key.value] = true
		}
	}
	if len(ids) >= 3 {
		return l.resolveIDBatch(ctx, kind, refs, ids, handles)
	}
	if err := l.Batch(ctx, kind, handles); err != nil {
		return err
	}
	for _, ref := range refs {
		if _, err := l.borrow(ctx, kind, ref); err != nil {
			return err
		}
	}
	return nil
}
