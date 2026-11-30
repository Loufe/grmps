package gramps

import "testing"

func TestVersionNoteComparesLeadingReleases(t *testing.T) {
	for server, noted := range map[string]bool{
		"": false, "3.26.1": false, "v3.26.1": false, "3.26.1.dev3": false, "3.26.1.post1": false,
		"3.26.2": true, "3.27.0rc1": true, "3.25.0.post1": true, "unknown": true,
	} {
		if got := VersionNote(server, "3.26.1") != ""; got != noted {
			t.Errorf("VersionNote(%q) noted = %t", server, got)
		}
	}
	for server, older := range map[string]bool{"3.24.0rc1": true, "3.26.0": true, "3.26.1rc1": false, "v3.27.0": false, "unknown": false} {
		if order, ok := CompareReleases(server, "3.26.1"); (ok && order < 0) != older {
			t.Errorf("CompareReleases(%q) = %d, %t", server, order, ok)
		}
	}
}
