package rootsmagic

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/Loufe/grmps/internal/collection"
)

// Read native data only from columns understood by the adapter and its import
// mapping. Unknown schema stays in the snapshot, but its data is never queried.
var tableColumns = map[string]string{
	"PersonTable":         "PersonID Sex UniqueID ParentID SpouseID Color Relate1 Relate2 Flags Living IsPrivate Proof Bookmark DateEdited Note",
	"NameTable":           "NameID OwnerID Given Surname Prefix Suffix Nickname NameType IsPrimary IsPrivate Proof Sentence SortDate BirthYear DeathYear DateEdited Note",
	"FamilyTable":         "FamilyID FatherID MotherID ChildID HusbOrder WifeOrder IsPrivate Note",
	"ChildTable":          "RecID ChildID FamilyID RelFather RelMother ChildOrder IsPrivate",
	"EventTable":          "EventID EventType OwnerType OwnerID FamilyID PlaceID SiteID Date SortDate IsPrimary IsPrivate Proof Status EditDate DateEdited Sentence Details Note",
	"FactTypeTable":       "FactTypeID OwnerType Name Abbrev GedcomTag UseValue UseDate UsePlace UseSite SentenceTemplate Flags",
	"PlaceTable":          "PlaceID PlaceType Name Abbrev Normalized Reverse MasterID Latitude Longitude IsPrivate Note",
	"SourceTable":         "SourceID Name RefNumber ActualText Comments IsPrivate TemplateID Fields",
	"CitationTable":       "CitationID SourceID Comments ActualText RefNumber Footnote ShortFootnote Bibliography Fields CitationName IsPrivate",
	"CitationLinkTable":   "LinkID CitationID OwnerType OwnerID Quality IsPrivate",
	"MultimediaTable":     "MediaID MediaType MediaPath MediaFile URL Caption Description Date SortDate RefNumber IsPrivate Thumbnail",
	"MediaLinkTable":      "LinkID MediaID OwnerType OwnerID IsPrimary Include1 Include2 Include3 Include4 SortOrder RectLeft RectTop RectRight RectBottom IsPrivate Caption Description Date RefNumber Note",
	"AncestryTable":       "LinkID LinkType rmID anID TreeID anVersion",
	"FamilySearchTable":   "LinkID LinkType rmID fsID TreeID",
	"URLTable":            "LinkID OwnerType OwnerID LinkType Name URL Note IsPrivate",
	"WitnessTable":        "WitnessID EventID PersonID WitnessOrder Role RoleID Given Surname Prefix Suffix Sentence Note IsPrivate",
	"RoleTable":           "RoleID RoleName RoleType EventType Sentence",
	"FANTypeTable":        "FANTypeID Name",
	"TaskTable":           "TaskID TaskType Name Details RefNumber Status Priority Date1 Date2 Date3 Filename IsPrivate Note",
	"TaskLinkTable":       "LinkID TaskID OwnerType OwnerID",
	"AddressTable":        "AddressID AddressType Name Street1 Street2 City State Zip Country Phone1 Phone2 Fax Email URL Latitude Longitude Note IsPrivate",
	"AddressLinkTable":    "LinkID OwnerType AddressID OwnerID AddressNum Details CallNumber MediaType IsPrivate",
	"SourceTemplateTable": "TemplateID Name Description Favorite Category Footnote ShortFootnote Bibliography FieldDefs",
	"PayloadTable":        "RecID OwnerType OwnerID PayloadType Title Data Content Note Date",
	"ConfigTable":         "RecID Title Data",
}

const (
	maxValueBytes    = 8 << 20
	maxRetainedBytes = 256 << 20
)

// decodedLimits is a backstop: the retained-data budget charges at least 512
// bytes per row, and no row yields more than one record and three links.
var decodedLimits = collection.Limits{Records: 1 << 20, Links: 1 << 21}

// Include container/decoded-record overhead so many empty rows cannot bypass
// the retained-data bound. SQLite separately limits allocations before Scan.
type readBudget struct{ remaining int64 }

func newReadBudget() *readBudget { return &readBudget{remaining: maxRetainedBytes} }

func (b *readBudget) retain(bytes int64) error {
	if bytes > b.remaining {
		return fmt.Errorf("RootsMagic snapshot exceeds retained data limit (%d bytes)", maxRetainedBytes)
	}
	b.remaining -= bytes
	return nil
}

func quoted(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func rejectVirtualTables(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA main.table_list")
	if err != nil {
		return fmt.Errorf("inspect SQLite tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var schema, name, kind string
		var columns, withoutRowid, strict int
		if err := rows.Scan(&schema, &name, &kind, &columns, &withoutRowid, &strict); err != nil {
			return err
		}
		if kind == "virtual" || kind == "shadow" {
			return fmt.Errorf("unsupported RootsMagic schema: %s is a %s table", name, kind)
		}
	}
	return rows.Err()
}

func readColumns(ctx context.Context, tx *sql.Tx, b *collection.Builder, name string, budget *readBudget) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA main.table_xinfo("+quoted(name)+")")
	if err != nil {
		return nil, fmt.Errorf("inspect table %s: %w", name, err)
	}
	defer func() { _ = rows.Close() }()
	allowed, known := tableColumns[name]
	supported := strings.Fields(allowed)
	var columns []string
	for rows.Next() {
		var ordinal, notNull, primaryKey, hidden int
		var column, dataType string
		var defaultValue any
		if err := rows.Scan(&ordinal, &column, &dataType, &notNull, &defaultValue, &primaryKey, &hidden); err != nil {
			return nil, err
		}
		if hidden != 0 {
			return nil, fmt.Errorf("unsupported RootsMagic schema: %s.%s is a hidden or generated column", name, column)
		}
		if err := budget.retain(int64(128 + len(column) + len(dataType))); err != nil {
			return nil, err
		}
		if !known {
			continue
		}
		if !slices.Contains(supported, column) {
			b.Warn("uninterpreted_column", name, "", "column "+column+" is unsupported; its data was not read")
			continue
		}
		columns = append(columns, column)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !known {
		var populated bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+quoted(name)+")").Scan(&populated); err != nil {
			return nil, fmt.Errorf("inspect table %s: %w", name, err)
		}
		if populated {
			b.Warn("uninterpreted_table", name, "", "table is unsupported; its data was not read")
		}
	}
	return columns, nil
}
