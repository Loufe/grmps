package rootsmagic

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/observe"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestReadPreservesRawValuesAndOwnershipWithoutRMNOCASE(t *testing.T) {
	file := rootsmagicfake.New(t, `ALTER TABLE PersonTable ADD COLUMN Color INTEGER; UPDATE PersonTable SET Color=9007199254740993 WHERE PersonID=1; PRAGMA writable_schema=ON; UPDATE sqlite_master SET sql=replace(sql,'COLLATE BINARY','COLLATE RMNOCASE') WHERE name IN ('NameTable','idxNames'); PRAGMA writable_schema=OFF; PRAGMA schema_version=100;`)
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(file)
	if !reflect.DeepEqual(before, after) || s.Origin.SHA256 != hash(before) {
		t.Fatal("reader changed source or lost its checksum")
	}
	if !s.Complete || len(s.Diagnostics) != 0 {
		t.Fatalf("valid graph is incomplete: %+v", s.Diagnostics)
	}
	person, _ := s.Get("person:1")
	if person.Label != "Alice Example" || person.Raw.Integer("Color") != 9007199254740993 {
		t.Fatalf("native fields lost: %+v", person)
	}
	if len(person.Identities) != 1 || person.Identities[0].Tree != "200" || person.Identities[0].ID != "100:1030:200" {
		t.Fatalf("identity not scoped: %+v", person.Identities)
	}
	media, _ := s.Get("media:40")
	if blob, ok := media.Raw["Thumbnail"].(collection.Blob); !ok || blob.Base64 != "AID/" {
		t.Fatalf("BLOB lost: %+v", media.Raw)
	}
	source, _ := s.Get("source:20")
	if len(source.Fields) != 1 || source.Fields[0].Value != "Example archive" {
		t.Fatalf("BLOB XML not decoded: %+v", source)
	}
	links := s.Outgoing("citation:30")
	if len(links) != 3 || links[1].To != "media:40" || links[1].Raw.Integer("RectLeft") != 10 {
		t.Fatalf("citation media ownership/crop lost: %+v", links)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(file + suffix); !os.IsNotExist(err) {
			t.Fatalf("reader created sidecar %s: %v", suffix, err)
		}
	}
	encoded, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(encoded), `9007199254740993`) {
		t.Fatalf("serialization lost integer: %v", err)
	}
}
func hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func TestReadEscapedSnapshotPathWithoutWrites(t *testing.T) {
	original := rootsmagicfake.New(t)
	path := filepath.Join(filepath.Dir(original), "tree # % ü.rmtree")
	if err := os.Rename(original, path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Read(t.Context(), path, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !reflect.DeepEqual(before, after) || snapshot.Origin.SHA256 != hash(before) || !snapshot.Complete {
		t.Fatal("escaped path changed the source or lost its snapshot", err)
	}
}

func TestReadWALModeSnapshotWithoutSidecars(t *testing.T) {
	file := rootsmagicfake.New(t, "PRAGMA journal_mode=WAL")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) < 20 || before[18] != 2 || before[19] != 2 {
		t.Fatal("fixture is not a WAL-mode database")
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(file + suffix); !os.IsNotExist(err) {
			t.Fatalf("fixture left sidecar %s: %v", suffix, err)
		}
	}
	snapshot, err := Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Get("person:1"); err != nil || snapshot.Origin.SHA256 != hash(before) {
		t.Fatal("WAL-mode snapshot not read", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(file + suffix); !os.IsNotExist(err) {
			t.Fatalf("reader created sidecar %s: %v", suffix, err)
		}
	}
	if after, err := os.ReadFile(file); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("reader changed the WAL-mode snapshot", err)
	}
}

func TestSupportingTreeShareKeysPreserveOwnersAndRawRows(t *testing.T) {
	file := rootsmagicfake.New(t, rootsmagicfake.TreeShareSupportingFixture, `
ALTER TABLE AncestryTable ADD COLUMN anVersion TEXT;
UPDATE AncestryTable SET anVersion='remote-revision' WHERE LinkID=100;`)
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil || !s.Complete || len(s.Diagnostics) != 0 {
		t.Fatal("supported TreeShare keys produced diagnostics", err)
	}
	for ref, key := range map[string]string{"citation:30": "900:9000:200", "media:40": "opaque-media-key"} {
		record, err := s.Get(ref)
		if err != nil || len(record.Identities) != 0 {
			t.Fatal("supporting key became a person identity", record, err)
		}
		found := false
		for _, field := range record.Fields {
			found = found || field.Name == "RootsMagic TreeShare anID" && field.Value == key
		}
		if !found {
			t.Fatal("supporting key lost its owner", ref, record.Fields)
		}
	}
	citation, _ := s.Get("citation:30")
	if citation.Fields[0].Name != "Page" || citation.Fields[0].Value != "42" || citation.Fields[len(citation.Fields)-1].Value != "remote-revision" {
		t.Fatal("citation fields or remote version lost", citation.Fields)
	}
	for _, table := range s.Tables {
		if table.Name == "AncestryTable" && (len(table.Rows) != 3 || len(table.Rows[1]) != 6 || table.Rows[1].String("anID") != "900:9000:200" || table.Rows[1].String("anVersion") != "remote-revision") {
			t.Fatal("interpreting TreeShare keys modified raw rows", table.Rows)
		}
	}
}

func TestSupportingTreeShareKeysStillReportBrokenAndUnknownLinks(t *testing.T) {
	file := rootsmagicfake.New(t, `INSERT INTO AncestryTable VALUES
(100,4,999,'missing-citation',''),(101,11,999,'missing-media',''),
(102,4,30,'',''),(103,99,1,'unrecognized','');`)
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, diagnostic := range s.Diagnostics {
		counts[diagnostic.Code]++
	}
	if counts["missing_identity_owner"] != 2 || counts["unknown_identity"] != 1 || counts["unknown_identity_type"] != 1 {
		t.Fatal("broken TreeShare rows were silently accepted", s.Diagnostics)
	}
}

// An all-zero component of any length is invalid, so the person keeps no
// identity and gets a per-record diagnostic rather than failing a later match.
func TestAncestryPersonKeysUseTheSharedParser(t *testing.T) {
	file := rootsmagicfake.New(t, `INSERT INTO AncestryTable VALUES(2,0,2,'00:1030:200','200'),(3,0,3,' 101:1030:201 ','201');`)
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	invalid, _ := s.Get("person:2")
	trimmed, _ := s.Get("person:3")
	if len(invalid.Identities) != 0 || len(trimmed.Identities) != 1 || trimmed.Identities[0].Key() != "ancestry/201/101:1030:201" {
		t.Fatal("Ancestry keys were not parsed like other identities", invalid.Identities, trimmed.Identities)
	}
	if !slices.ContainsFunc(s.Diagnostics, func(d collection.Diagnostic) bool { return d.Code == "unknown_identity" && d.Ref == "person:2" }) {
		t.Fatal("invalid Ancestry key was not reported", s.Diagnostics)
	}
}

func TestNativeRepositoriesRemainDistinctFromMailingAddresses(t *testing.T) {
	file := rootsmagicfake.New(t, rootsmagicfake.RepositoryFixture, `
INSERT INTO SourceTable VALUES(21,'Another register',NULL,0);
INSERT INTO AddressLinkTable VALUES(61,3,50,21,0,'');
INSERT INTO AddressTable(AddressID,AddressType,Name,City) VALUES(51,0,'Mailing address','Home town');
INSERT INTO AddressLinkTable VALUES(62,0,51,1,0,'');`)
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil || !s.Complete || len(s.Diagnostics) != 0 {
		t.Fatal("valid repository graph rejected", err)
	}
	repository, err := s.Get("repository:50")
	if err != nil || repository.Kind != "repository" || repository.Label != "Example archive" || repository.Raw.Integer("AddressID") != 50 || repository.Raw.String("Street2") != "Second line" {
		t.Fatal("native repository details lost", repository, err)
	}
	address, err := s.Get("address:51")
	if err != nil || address.Kind != "address" {
		t.Fatal("mailing address became a repository", address, err)
	}
	for _, source := range []string{"source:20", "source:21"} {
		links := s.Outgoing(source)
		if len(links) != 1 || links[0].Kind != "repository" || links[0].To != repository.Ref {
			t.Fatal("shared repository ownership lost", source, links)
		}
	}
	after, err := os.ReadFile(file)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("repository interpretation changed original bytes", err)
	}
	b, err := s.Extract(context.Background(), collection.Selection{People: []string{"person:1"}, MaxPeople: 100})
	if err != nil {
		t.Fatal(err)
	}
	selected, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := selected.Get(repository.Ref); err != nil {
		t.Fatal("evidence closure omitted the repository", err)
	}
}

func TestReadReportsUnsupportedAndBrokenData(t *testing.T) {
	file := rootsmagicfake.New(t, `UPDATE CitationTable SET Fields='<broken'; UPDATE EventTable SET Date='unknown'; INSERT INTO MediaLinkTable VALUES(3,999,77,1,0,0,0); INSERT INTO ChildTable VALUES(2,999,5,0,0,1); CREATE TABLE FutureTable(ID INTEGER, Payload BLOB); INSERT INTO FutureTable VALUES(1,X'1234');`)
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, d := range s.Diagnostics {
		codes[d.Code] = true
	}
	for _, code := range []string{"invalid_xml", "unknown_date", "unknown_owner", "missing_reference", "uninterpreted_table"} {
		if !codes[code] {
			t.Fatalf("missing diagnostic %s: %+v", code, s.Diagnostics)
		}
	}
	if s.Complete {
		t.Fatal("broken graph reported complete")
	}
	var retained bool
	for _, table := range s.Tables {
		if table.Name == "FutureTable" {
			t.Fatal("unknown table values were read")
		}
	}
	for _, entry := range s.Schema {
		retained = retained || entry.Name == "FutureTable"
	}
	if !retained {
		t.Fatal("unknown table schema discarded")
	}
}

func TestReadRejectsExecutableSchemasWithoutEvaluatingGeneratedValues(t *testing.T) {
	for _, statement := range []string{
		`ALTER TABLE PersonTable ADD COLUMN Future BLOB AS (zeroblob(1000000000)) VIRTUAL`,
		`ALTER TABLE PersonTable DROP COLUMN Note; ALTER TABLE PersonTable ADD COLUMN Note BLOB AS (zeroblob(1000000000)) VIRTUAL`,
		`CREATE TABLE FutureTable(ID INTEGER, Payload BLOB AS (zeroblob(1000000000)) VIRTUAL)`,
		`CREATE TABLE FutureTable(ID INTEGER, Payload BLOB AS (zeroblob(1)) STORED)`,
		`CREATE VIRTUAL TABLE FutureTable USING fts5(Payload)`,
	} {
		file := rootsmagicfake.New(t, statement)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := Read(t.Context(), file, collection.ReadOptions{})
		runtime.ReadMemStats(&after)
		if err == nil || !strings.Contains(err.Error(), "unsupported RootsMagic schema") {
			t.Fatalf("executable schema accepted: %s: %v", statement, err)
		}
		if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 16<<20 {
			t.Fatalf("schema inspection allocated %d bytes", allocated)
		}
	}
}

func TestReadSkipsUnsupportedColumnsButRetainsTheirSchema(t *testing.T) {
	file := rootsmagicfake.New(t, `ALTER TABLE PersonTable ADD COLUMN Future TEXT; UPDATE PersonTable SET Future='uninterpreted value'`)
	s, err := Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	person, _ := s.Get("person:1")
	if _, exists := person.Raw["Future"]; exists || s.Complete {
		t.Fatal("unsupported column read or reported complete", person.Raw)
	}
	if len(s.Diagnostics) != 1 || s.Diagnostics[0].Code != "uninterpreted_column" {
		t.Fatal("omitted column not diagnosed", s.Diagnostics)
	}
	found := false
	for _, entry := range s.Schema {
		found = found || entry.Name == "PersonTable" && entry.SQL != nil && strings.Contains(*entry.SQL, "Future TEXT")
	}
	if !found {
		t.Fatal("unsupported column schema was lost")
	}
}

func TestReadBoundsNativeValuesAndRetainedRows(t *testing.T) {
	file := rootsmagicfake.New(t, fmt.Sprintf("UPDATE MultimediaTable SET Thumbnail=zeroblob(%d) WHERE MediaID=40", maxValueBytes+1))
	if _, err := Read(t.Context(), file, collection.ReadOptions{}); err == nil || !strings.Contains(err.Error(), "too big") {
		t.Fatal("oversized native BLOB accepted", err)
	}
	db, err := sql.Open("sqlite3", rootsmagicfake.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(db.Close()) }()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(conn.Close()) }()
	tx, err := conn.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(tx.Rollback()) }()
	table, err := readTable(t.Context(), conn, "PersonTable", []string{"PersonID", "Note"}, &readBudget{remaining: 1000})
	if err == nil || !strings.Contains(err.Error(), "retained data limit") || len(table.Rows) != 1 {
		t.Fatal("retained-row limit did not stop reading", len(table.Rows), err)
	}
}

func TestReadRejectsIncompleteOrChangedSnapshots(t *testing.T) {
	for _, suffix := range []string{"-wal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			file := rootsmagicfake.New(t)
			if err := os.WriteFile(file+suffix, []byte("pending"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Read(context.Background(), file, collection.ReadOptions{}); err == nil || !strings.Contains(err.Error(), "sidecar") {
				t.Fatalf("active snapshot accepted: %v", err)
			}
		})
	}
	file := rootsmagicfake.New(t)
	changed := false
	ctx := observe.With(context.Background(), func(e observe.Event) {
		if changed {
			return
		}
		changed = true
		f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("external change")); err != nil {
			t.Fatal(err)
		}
		testcheck.Check(t).Error(f.Close())
	})
	if _, err := Read(ctx, file, collection.ReadOptions{}); err == nil || !strings.Contains(err.Error(), "source changed") {
		t.Fatalf("changed snapshot accepted: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Read(ctx, rootsmagicfake.New(t), collection.ReadOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if _, err := Read(context.Background(), rootsmagicfake.New(t, `DROP TABLE NameTable;`), collection.ReadOptions{}); err == nil || !strings.Contains(err.Error(), "missing NameTable") {
		t.Fatalf("unsupported schema accepted: %v", err)
	}
}

func TestMediaUsesRelativePathsBeforeBasenamesAndPreservesRecords(t *testing.T) {
	file := rootsmagicfake.New(t, `INSERT INTO MultimediaTable VALUES(42,'missing','absent.png','Missing',NULL,'.'),(43,'C:\old','same.jpg','Ambiguous',NULL,'.'),(44,'unknown','only.png','Fallback',NULL,'.');`)
	root := t.TempDir()
	for _, rel := range []string{"scans/page.jpg", "other/page.jpg", "first/same.jpg", "second/same.jpg", "fallback/only.png"} {
		name := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("identical original bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "fallback/only.png"), filepath.Join(root, "absent.png")); err != nil {
		t.Fatal(err)
	}
	s, err := Read(context.Background(), file, collection.ReadOptions{MediaRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]collection.MediaFile{}
	for _, m := range s.Media {
		status[m.Ref] = m
	}
	if status["media:40"].Status != "matched_by_path" || status["media:40"].Path != "scans/page.jpg" || status["media:41"].Path != "other/page.jpg" {
		t.Fatalf("relative paths ignored: %+v", status)
	}
	if status["media:40"].SHA256 != status["media:41"].SHA256 || status["media:40"].SHA256 == "" || len(s.Media) != 5 {
		t.Fatal("same bytes collapsed records or omitted hashes")
	}
	if status["media:42"].Status != "missing" || status["media:43"].Status != "ambiguous" || len(status["media:43"].Candidates) != 2 || status["media:44"].Status != "matched_by_filename" {
		t.Fatalf("resolution diagnostics incorrect: %+v", status)
	}
}

func TestReadFamilySearchPersonIdentity(t *testing.T) {
	for _, tc := range []struct {
		id, tree string
		valid    bool
	}{{"test-123", "", true}, {"invalid", "", false}, {"TEST-123", "private-tree", false}} {
		t.Run(tc.id+tc.tree, func(t *testing.T) {
			file := rootsmagicfake.New(t, fmt.Sprintf("CREATE TABLE FamilySearchTable(LinkID INTEGER, LinkType INTEGER, rmID INTEGER, fsID TEXT, TreeID TEXT); INSERT INTO FamilySearchTable VALUES(1,0,1,'%s','%s');", tc.id, tc.tree))
			s, err := Read(context.Background(), file, collection.ReadOptions{})
			if err != nil {
				t.Fatal(err)
			}
			person, _ := s.Get("person:1")
			if tc.valid {
				if len(person.Identities) != 2 || person.Identities[1].Provider != "familysearch" || person.Identities[1].Tree != "family-tree" || person.Identities[1].ID != "TEST-123" {
					t.Fatal(person.Identities)
				}
			} else if s.Complete || len(person.Identities) != 1 {
				t.Fatal("invalid identity not reported", s.Diagnostics)
			}
		})
	}
}

func TestEventOwnerMetadataDoesNotCopyEventPrivacyOrMutateNativeRows(t *testing.T) {
	file := rootsmagicfake.New(t, "ALTER TABLE EventTable ADD COLUMN IsPrivate INTEGER DEFAULT 1; UPDATE EventTable SET IsPrimary=1 WHERE EventID=7;")
	s, err := Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	event, err := s.Get("event:7")
	if err != nil {
		t.Fatal(err)
	}
	if event.Raw.Integer("IsPrivate") != 1 || event.Raw.Integer("IsPrimary") != 1 {
		t.Fatal("native event privacy/preference lost", event)
	}
	found := false
	for _, link := range s.Outgoing("person:1") {
		if link.Kind == "event" && link.To == "event:7" {
			found = true
			if link.EventRole() != "Primary" || !link.PreferredVital() {
				t.Fatal("owner preference not normalized", link)
			}
			if _, copied := link.Raw["IsPrivate"]; copied {
				t.Fatal("event privacy falsely became participation privacy", link)
			}
		}
	}
	if !found {
		t.Fatal("native event owner lost")
	}
	if _, invented := event.Raw["Role"]; invented {
		t.Fatal("normalization modified the original event row", event)
	}
	if s.Version != collection.SnapshotVersion {
		t.Fatal("raw snapshot format changed", s.Version)
	}
}

func TestReadDecodesNameTypesAndUntitledLabels(t *testing.T) {
	file := rootsmagicfake.New(t, `UPDATE NameTable SET Prefix='Dr', Suffix='Jr' WHERE NameID=11; INSERT INTO NameTable VALUES(13,1,'Alice','Other','','','',42,0,1880,1950,''),(14,1,'Alice','Text','','','','married',0,1880,1950,'');`)
	s, err := Read(context.Background(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	name, _ := s.Get("name:11")
	person, _ := s.Get("person:1")
	if name.Label != "Alice Example Jr" || person.Label != "Alice Example Jr" || name.Name.Title != "Dr" || name.Raw.String("Prefix") != "Dr" || name.Raw.Integer("NameType") != 0 {
		t.Fatalf("titled name = %+v, person label %q", name, person.Label)
	}
	married, _ := s.Get("name:12")
	unknown, _ := s.Get("name:13")
	text, _ := s.Get("name:14")
	if married.Name.Type != "Married Name" || unknown.Name.Type != "RootsMagic name type 42" || text.Name.Type != "" || text.Raw.String("NameType") != "married" {
		t.Fatal("name types", married.Name, unknown.Name, text.Name)
	}
	codes := map[string]string{}
	for _, d := range s.Diagnostics {
		codes[d.Ref] = d.Code
	}
	if s.Complete || codes["name:13"] != "unknown_name_type" || codes["name:14"] != "invalid_name_type" {
		t.Fatal("name type diagnostics", s.Diagnostics)
	}
}
