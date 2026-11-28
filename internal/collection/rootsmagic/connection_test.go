package rootsmagic

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/testutil/rootsmagicfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

func TestSnapshotConnectionsRemainBoundedAndReadOnly(t *testing.T) {
	db, err := openSnapshot(rootsmagicfake.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(db.Close()) }()
	db.SetMaxIdleConns(0) // Every iteration must open a new native connection.
	for range 2 {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for pragma, want := range map[string]int{"query_only": 1, "trusted_schema": 0} {
			var got int
			if err := conn.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Fatal("snapshot connection lost its safety setting", pragma, got, err)
			}
		}
		if err := conn.Raw(func(raw any) error {
			native := raw.(driver.Conn).Raw()
			if limit := native.Limit(sqlite3.LIMIT_LENGTH, -1); limit != maxValueBytes {
				return fmt.Errorf("connection limit %d, want %d", limit, maxValueBytes)
			}
			if readOnly, _ := native.ReadOnly("main"); !readOnly {
				return fmt.Errorf("file URI did not open main read-only")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := conn.ExecContext(t.Context(), "DELETE FROM PersonTable"); err == nil {
			t.Fatal("snapshot accepted a write")
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSnapshotQueryCancellationInterruptsSQLite(t *testing.T) {
	db, err := openSnapshot(rootsmagicfake.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(db.Close()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var total int64
	err = db.QueryRowContext(ctx, "WITH RECURSIVE count(n) AS (VALUES(0) UNION ALL SELECT n+1 FROM count) SELECT sum(n) FROM count").Scan(&total)
	if err == nil || ctx.Err() == nil {
		t.Fatal("unbounded native query ignored cancellation", err, ctx.Err())
	}
	var one int
	if err := db.QueryRowContext(t.Context(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatal("cancelled query poisoned the next connection use", one, err)
	}
}

func TestSQLiteAdapterRetainsExactNativeValueKinds(t *testing.T) {
	file := rootsmagicfake.New(t, `CREATE TABLE ConfigTable(RecID INTEGER PRIMARY KEY, Title TEXT, Data BLOB);
INSERT INTO ConfigTable VALUES(1,'integer',9007199254740993),(2,'real',1.25),(3,'text','café'||char(0)||'text'),(4,'blob',X'00FF80'),(5,'empty blob',X''),(6,'null',NULL);`)
	snapshot, err := Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wanted := []any{int64(9007199254740993), float64(1.25), "café\x00text", collection.Blob{Base64: "AP+A"}, collection.Blob{Base64: ""}, nil}
	for _, table := range snapshot.Tables {
		if table.Name != "ConfigTable" {
			continue
		}
		if len(table.Rows) != len(wanted) {
			t.Fatal("native rows were lost", table)
		}
		for i, row := range table.Rows {
			if !reflect.DeepEqual(row["Data"], wanted[i]) {
				t.Errorf("row %d: got %#v (%T), want %#v (%T)", i, row["Data"], row["Data"], wanted[i], wanted[i])
			}
		}
		return
	}
	t.Fatal("native configuration rows were lost", filepath.Base(file))
}

func TestSQLiteDeclarationsDoNotCoerceNativeValues(t *testing.T) {
	file := rootsmagicfake.New(t, `CREATE TABLE ConfigTable(RecID INTEGER PRIMARY KEY, Title BOOLEAN, Data TIMESTAMP); INSERT INTO ConfigTable VALUES(1,1,'2001-02-03T04:05:06Z'),(2,0,9007199254740993);`)
	snapshot, err := Read(t.Context(), file, collection.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range snapshot.Tables {
		if table.Name != "ConfigTable" {
			continue
		}
		if len(table.Rows) != 2 || table.Rows[0]["Title"] != int64(1) || table.Rows[1]["Title"] != int64(0) || table.Rows[0]["Data"] != "2001-02-03T04:05:06Z" || table.Rows[1]["Data"] != int64(9007199254740993) {
			t.Fatal("declared SQL types changed original values", table.Rows)
		}
		return
	}
	t.Fatal("configuration rows missing")
}

func TestSnapshotFileURIKeepsReadOnlyOptionsSeparateFromPaths(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"/tmp/tree # % ü.rmtree", "file:///tmp/tree%20%23%20%25%20%C3%BC.rmtree?mode=ro&immutable=1"},
		{"C:/tree # % ü.rmtree", "file:///C:/tree%20%23%20%25%20%C3%BC.rmtree?mode=ro&immutable=1"},
		{"c:/tree?mode=rw.rmtree", "file:///c:/tree%3Fmode=rw.rmtree?mode=ro&immutable=1"},
		{"/tmp/tree?mode=rw.rmtree", "file:///tmp/tree%3Fmode=rw.rmtree?mode=ro&immutable=1"},
	} {
		if got := snapshotFileURI(tc.path); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.path, got, tc.want)
		}
	}
}
