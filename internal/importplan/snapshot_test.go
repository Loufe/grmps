package importplan

import (
	"testing"

	"github.com/Loufe/grmps/internal/resource"
)

func TestSnapshotComparisonRejectsUnserializableValuesAndPreservesUnknownFields(t *testing.T) {
	invalid := resource.Object{"invalid": make(chan int)}
	if sameSnapshot(invalid, invalid) {
		t.Fatal("failed clones compared equal")
	}
	before := resource.Object{"handle": "n", "change": 1, "unknown": resource.Object{"evidence": "one"}}
	after := resource.Object{"handle": "n", "change": 2, "unknown": resource.Object{"evidence": "one"}}
	if !sameSnapshot(before, after) {
		t.Fatal("managed timestamp prevented equality")
	}
	after["unknown"] = resource.Object{"evidence": "two"}
	if sameSnapshot(before, after) {
		t.Fatal("unknown evidence change disappeared")
	}
	if before["change"] != 1 {
		t.Fatal("comparison mutated input")
	}
}
