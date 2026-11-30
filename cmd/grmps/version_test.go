package main

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	for _, test := range []struct {
		name, stamped, module, want string
	}{
		{"release archive", "v0.1.0", "(devel)", "v0.1.0"},
		{"development checkout", "abc123-dirty", "(devel)", "abc123-dirty"},
		{"go install", "dev", "v0.2.0", "v0.2.0"},
		{"unversioned source", "dev", "(devel)", "dev"},
	} {
		t.Run(test.name, func(t *testing.T) {
			info := &debug.BuildInfo{Main: debug.Module{Version: test.module}}
			if got := buildVersion(test.stamped, info); got != test.want {
				t.Fatalf("version = %q, want %q", got, test.want)
			}
		})
	}
	if got := buildVersion("dev", nil); got != "dev" {
		t.Fatalf("binary without build information = %q", got)
	}
}
