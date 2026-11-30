// Package rootsmagicfake builds synthetic native snapshots for offline tests.
package rootsmagicfake

import (
	"path/filepath"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

// New creates a closed SQLite fixture. Statements can extend or alter the
// schema to exercise unsupported fields and formats without private exports.
// FTS5 is registered only in this fixture writer so rejection tests can create
// real virtual/shadow tables; the production reader does not load extensions.
func New(t testing.TB, statements ...string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "synthetic tree.rmtree")
	db, err := driver.Open(file, fts5.Register)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(db.Close()) }()
	for _, statement := range append([]string{schema, data}, statements...) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("fixture SQL: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

const schema = `
CREATE TABLE PersonTable(PersonID INTEGER PRIMARY KEY, Sex INTEGER, UniqueID TEXT, Note TEXT);
CREATE TABLE NameTable(NameID INTEGER PRIMARY KEY, OwnerID INTEGER, Given TEXT COLLATE BINARY, Surname TEXT, Prefix TEXT, Suffix TEXT, Nickname TEXT, NameType INTEGER, IsPrimary INTEGER, BirthYear INTEGER, DeathYear INTEGER, Note TEXT);
CREATE INDEX idxNames ON NameTable(Given COLLATE BINARY);
CREATE TABLE FamilyTable(FamilyID INTEGER PRIMARY KEY, FatherID INTEGER, MotherID INTEGER, Note TEXT);
CREATE TABLE ChildTable(RecID INTEGER PRIMARY KEY, ChildID INTEGER, FamilyID INTEGER, RelFather INTEGER, RelMother INTEGER, ChildOrder INTEGER);
CREATE TABLE EventTable(EventID INTEGER PRIMARY KEY, EventType INTEGER, OwnerType INTEGER, OwnerID INTEGER, PlaceID INTEGER, SiteID INTEGER, Date TEXT, IsPrimary INTEGER, Details TEXT, Note TEXT);
CREATE TABLE FactTypeTable(FactTypeID INTEGER PRIMARY KEY, Name TEXT);
CREATE TABLE PlaceTable(PlaceID INTEGER PRIMARY KEY, Name TEXT, MasterID INTEGER);
CREATE TABLE SourceTable(SourceID INTEGER PRIMARY KEY, Name TEXT, Fields BLOB, TemplateID INTEGER);
CREATE TABLE CitationTable(CitationID INTEGER PRIMARY KEY, SourceID INTEGER, Fields TEXT, CitationName TEXT, ActualText TEXT);
CREATE TABLE CitationLinkTable(LinkID INTEGER PRIMARY KEY, CitationID INTEGER, OwnerType INTEGER, OwnerID INTEGER, Quality INTEGER);
CREATE TABLE MultimediaTable(MediaID INTEGER PRIMARY KEY, MediaPath TEXT, MediaFile TEXT, Caption TEXT, Thumbnail BLOB, Date TEXT);
CREATE TABLE MediaLinkTable(LinkID INTEGER PRIMARY KEY, MediaID INTEGER, OwnerType INTEGER, OwnerID INTEGER, SortOrder INTEGER, RectLeft INTEGER, RectRight INTEGER);
CREATE TABLE AncestryTable(LinkID INTEGER PRIMARY KEY, LinkType INTEGER, rmID INTEGER, anID TEXT, TreeID TEXT);
CREATE TABLE URLTable(LinkID INTEGER PRIMARY KEY, OwnerType INTEGER, OwnerID INTEGER, Name TEXT, URL TEXT);
`
const data = `
INSERT INTO PersonTable VALUES(1,1,'snapshot-uuid-1','Person note'),(2,0,'snapshot-uuid-2',''),(3,1,'snapshot-uuid-3','');
INSERT INTO NameTable VALUES(11,1,'Alice','Example','','','Ally',0,1,1880,1950,'Name note'),(12,1,'Alice','Alternate','','','',5,0,1880,1950,''),(21,2,'Pat','Example','','','',0,1,1850,1920,''),(31,3,'Jo','Example','','','',0,1,1855,1925,'');
INSERT INTO FamilyTable VALUES(5,2,3,'Family note');
INSERT INTO ChildTable VALUES(1,1,5,0,1,0);
INSERT INTO EventTable VALUES(7,1,0,1,8,0,'D.+18800000..+00000000..',0,'Birth details','Event note'),(9,2,1,5,8,0,'Tabout 1879',0,'Marriage details','');
INSERT INTO FactTypeTable VALUES(1,'Birth'),(2,'Marriage');
INSERT INTO PlaceTable VALUES(8,'Example town',0);
INSERT INTO SourceTable VALUES(20,'Example register',CAST('<Root><Fields><Field><Name>Author</Name><Value>Example archive</Value></Field></Fields></Root>' AS BLOB),0);
INSERT INTO CitationTable VALUES(30,20,'<Root><Fields><Field><Name>Page</Name><Value>42</Value></Field></Fields></Root>','Birth entry','Transcription');
INSERT INTO CitationLinkTable VALUES(1,30,2,7,3),(2,30,7,11,2),(3,30,1,5,1);
INSERT INTO MultimediaTable VALUES(40,'scans','page.jpg','Register scan',X'0080FF','.'),(41,'other','page.jpg','Different metadata',NULL,'.');
INSERT INTO MediaLinkTable VALUES(1,40,4,30,0,10,90),(2,41,0,1,1,0,100);
INSERT INTO AncestryTable VALUES(1,0,1,'100:1030:200','200');
INSERT INTO URLTable VALUES(1,4,30,'Original','https://example.invalid/entry');
`

// RepositoryFixture adds a repository with contact details and a source link.
// It is optional so tests of unsupported native tables remain independent.
const RepositoryFixture = `
CREATE TABLE AddressTable(AddressID INTEGER PRIMARY KEY, AddressType INTEGER, Name TEXT, Street1 TEXT, Street2 TEXT, City TEXT, State TEXT, Zip TEXT, Country TEXT, Phone1 TEXT, Phone2 TEXT, Fax TEXT, Email TEXT, URL TEXT, Latitude INTEGER, Longitude INTEGER, Note TEXT);
CREATE TABLE AddressLinkTable(LinkID INTEGER PRIMARY KEY, OwnerType INTEGER, AddressID INTEGER, OwnerID INTEGER, AddressNum INTEGER, Details TEXT);
INSERT INTO AddressTable VALUES(50,1,'Example archive','First street','Second line','Example city','Example state','12345','Example country','111','222','333','archive@example.invalid','https://example.invalid/archive',0,0,'Repository note');
INSERT INTO AddressLinkTable VALUES(60,3,50,20,0,'Original repository link details');
`

// TreeShareSupportingFixture includes native citation and opaque image keys.
const TreeShareSupportingFixture = `
INSERT INTO AncestryTable VALUES(100,4,30,'900:9000:200','200'),(101,11,40,'opaque-media-key','');
`
