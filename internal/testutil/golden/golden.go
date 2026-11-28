// Package golden compares test output with checked-in files under testdata.
// Run go test with -update to rewrite them after reviewing an intended change.
package golden

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files with current output")

// Assert compares got with testdata/golden/name, rewriting the file with -update.
func Assert(t testing.TB, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file %s (run go test -update to create it): %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("output differs from %s; review it and run go test -update if intended:\n%s", path, got)
	}
}

// JSON encodes value with stable indentation and compares it with Assert.
func JSON(t testing.TB, name string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	Assert(t, name, append(data, '\n'))
}
