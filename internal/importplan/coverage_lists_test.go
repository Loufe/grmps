package importplan

import "testing"

func TestCoverageNoteScope(t *testing.T) {
	lists, err := NewCoverageLists("1030:200", []string{"12345678901"}, []string{"person:4"})
	if err != nil {
		t.Fatal(err)
	}
	lists.AddNote("N1", "123456789012: Example (1900-1980), person:3 and 999:1030:201.", "1030:200")
	if lists.NoteKeys["N1"] != 3 || !lists.Queued["123456789012:1030:200"] || !lists.Queued["999:1030:201"] || !lists.Queued["person:3"] || !lists.Excluded["person:4"] {
		t.Fatal(lists)
	}
	lists.AddNote("N2", "123456789012", "")
	if lists.NoteKeys["N2"] != 0 {
		t.Fatal(lists)
	}
}
