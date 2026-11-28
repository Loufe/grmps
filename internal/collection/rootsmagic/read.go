// Package rootsmagic reads standalone native RootsMagic SQLite snapshots.
package rootsmagic

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/observe"
)

func Read(ctx context.Context, path string, options collection.ReadOptions) (*collection.Snapshot, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := standalone(path); err != nil {
		return nil, err
	}
	digest, err := fileinput.Digest(ctx, path)
	if err != nil {
		return nil, err
	}
	db, err := openSnapshot(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	s := collection.NewSnapshot(collection.Origin{Format: "rootsmagic", Path: path, SHA256: digest.SHA256, Bytes: digest.Bytes})
	b, budget := collection.NewBuilder(s, decodedLimits), newReadBudget()
	if err := readSchema(ctx, tx, s, budget); err != nil {
		return nil, err
	}
	if err := rejectVirtualTables(ctx, tx); err != nil {
		return nil, err
	}
	for _, entry := range s.Schema {
		if entry.Type != "table" || strings.HasPrefix(entry.Name, "sqlite_") {
			continue
		}
		columns, err := readColumns(ctx, tx, b, entry.Name, budget)
		if err != nil {
			return nil, err
		}
		if len(columns) == 0 {
			continue
		}
		s.Tables = append(s.Tables, collection.Table{Name: entry.Name, Columns: columns})
	}
	for i, selected := range s.Tables {
		observe.Emit(ctx, observe.Event{Kind: "progress", Message: "Read RootsMagic table " + selected.Name})
		table, err := readTable(ctx, conn, selected.Name, selected.Columns, budget)
		if err != nil {
			return nil, err
		}
		s.Tables[i] = table
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if err := decode(b, s.Tables, budget); err != nil {
		return nil, err
	}
	if _, err := b.Snapshot(); err != nil {
		return nil, err
	}
	if err := standalone(path); err != nil {
		return nil, err
	}
	if err := s.Finish(ctx, options, "source changed during reading; retry with a standalone export"); err != nil {
		return nil, err
	}
	return s, nil
}

func standalone(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("source must be a regular SQLite file")
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Stat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Size() != 0 {
			return fmt.Errorf("source has a nonempty %s sidecar; close RootsMagic and copy a standalone export", suffix)
		}
	}
	return nil
}

func readSchema(ctx context.Context, tx *sql.Tx, s *collection.Snapshot, budget *readBudget) error {
	rows, err := tx.QueryContext(ctx, "SELECT type, name, tbl_name, sql FROM sqlite_master ORDER BY name")
	if err != nil {
		return fmt.Errorf("read SQLite schema: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var entry collection.SchemaEntry
		if err := rows.Scan(&entry.Type, &entry.Name, &entry.Table, &entry.SQL); err != nil {
			return err
		}
		size := 128 + len(entry.Type) + len(entry.Name) + len(entry.Table)
		if entry.SQL != nil {
			size += len(*entry.SQL)
		}
		if err := budget.retain(int64(size)); err != nil {
			return err
		}
		s.Schema = append(s.Schema, entry)
	}
	return rows.Err()
}

// readTable borrows the connection only inside Raw. The surrounding read-only
// transaction remains on this same connection throughout schema and row reads.
func readTable(ctx context.Context, conn *sql.Conn, name string, columns []string, budget *readBudget) (collection.Table, error) {
	var table collection.Table
	err := conn.Raw(func(raw any) error {
		native := raw.(driver.Conn).Raw()
		old := native.SetInterrupt(ctx)
		defer native.SetInterrupt(old)
		var err error
		table, err = readNativeTable(ctx, native, name, columns, budget)
		return err
	})
	return table, err
}

func readNativeTable(ctx context.Context, conn *sqlite3.Conn, name string, columns []string, budget *readBudget) (collection.Table, error) {
	projection := make([]string, len(columns))
	for i, column := range columns {
		projection[i] = quoted(column)
	}
	// Avoid indexes requiring RMNOCASE, keeping native row order. Native getters
	// preserve SQLite storage classes instead of the SQL driver's bool/date hints.
	rows, _, err := conn.Prepare("SELECT " + strings.Join(projection, ",") + " FROM " + quoted(name) + " NOT INDEXED")
	if err != nil {
		return collection.Table{}, fmt.Errorf("read table %s: %w", name, err)
	}
	defer func() { _ = rows.Close() }()
	table := collection.Table{Name: name, Columns: columns, Rows: []collection.Row{}}
	for rows.Step() {
		if err := ctx.Err(); err != nil {
			return table, err
		}
		if err := budget.retain(int64(512 + 128*len(columns))); err != nil {
			return table, err
		}
		row := make(collection.Row, len(columns))
		for i, key := range columns {
			value, err := readNativeValue(rows, i, budget)
			if err != nil {
				return table, fmt.Errorf("%s.%s: %w", name, key, err)
			}
			row[key] = value
		}
		table.Rows = append(table.Rows, row)
	}
	if err := ctx.Err(); err != nil {
		return table, err
	}
	return table, rows.Err()
}

func readNativeValue(row *sqlite3.Stmt, index int, budget *readBudget) (any, error) {
	switch row.ColumnType(index) {
	case sqlite3.NULL:
		return nil, nil
	case sqlite3.INTEGER:
		return row.ColumnInt64(index), nil
	case sqlite3.FLOAT:
		return row.ColumnFloat(index), nil
	case sqlite3.TEXT, sqlite3.BLOB:
		blob := row.ColumnType(index) == sqlite3.BLOB
		var raw []byte
		if blob {
			raw = row.ColumnRawBlob(index)
		} else {
			raw = row.ColumnRawText(index)
		}
		if len(raw) > maxValueBytes {
			return nil, fmt.Errorf("exceeds value limit (%d bytes)", maxValueBytes)
		}
		retained := len(raw)
		if blob {
			retained = base64.StdEncoding.EncodedLen(len(raw))
		}
		if err := budget.retain(int64(retained)); err != nil {
			return nil, err
		}
		if blob {
			return collection.Blob{Base64: base64.StdEncoding.EncodeToString(raw)}, nil
		}
		return string(raw), nil
	default:
		return nil, fmt.Errorf("unsupported SQLite storage class")
	}
}

// openSnapshot opens only an existing file. The initializer applies safeguards
// to every connection, including a replacement opened by database/sql.
func openSnapshot(path string) (*sql.DB, error) {
	return driver.Open(snapshotFileURI(filepath.ToSlash(path)), func(conn *sqlite3.Conn) error {
		conn.Limit(sqlite3.LIMIT_LENGTH, maxValueBytes)
		return conn.Exec("PRAGMA trusted_schema = OFF; PRAGMA query_only = ON")
	})
}

// snapshotFileURI accepts a path with native separators already converted to
// slashes, so Windows drive handling and escaping have the same testable rules
// on every build target. Path data can never supply URI query options.
// Immutable snapshots take no locks and never open or create -shm and -wal
// sidecars, even in WAL mode. They would also ignore a pending WAL, so Read
// first rejects nonempty sidecars, and its hash check detects later changes.
func snapshotFileURI(path string) string {
	if len(path) >= 3 && path[1] == ':' && path[2] == '/' {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	return u.String()
}
