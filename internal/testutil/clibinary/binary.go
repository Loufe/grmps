// Package clibinary shares one lazily built executable within a test process.
package clibinary

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

var executable struct {
	once            sync.Once
	root, dir, path string
	err             error
}

// Main captures the source root before tests change working directories and
// retains the binary until every test and its cleanup have finished.
func Main(m *testing.M, sourceRoot string) {
	root, err := filepath.Abs(sourceRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, "locate subprocess CLI source:", err)
		os.Exit(1)
	}
	executable.root = root
	code := m.Run()
	if executable.dir != "" {
		if err := os.RemoveAll(executable.dir); err != nil {
			fmt.Fprintln(os.Stderr, "remove subprocess CLI fixture:", err)
			code = 1
		}
	}
	os.Exit(code)
}

// Path keeps processes and their state independent; only compilation is shared.
func Path(t *testing.T) string {
	t.Helper()
	executable.once.Do(func() {
		if executable.root == "" {
			executable.err = fmt.Errorf("subprocess CLI fixture requires clibinary.Main")
			return
		}
		executable.dir, executable.err = os.MkdirTemp("", "grmps-test-cli-*")
		if executable.err != nil {
			return
		}
		executable.path = filepath.Join(executable.dir, "grmps")
		if runtime.GOOS == "windows" {
			executable.path += ".exe"
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		args := []string{"build", "-buildvcs=false"}
		if raceEnabled {
			args = append(args, "-race")
		}
		args = append(args, "-o", executable.path, "./cmd/grmps")
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = executable.root
		// Build with the toolchain that compiled the tests, whichever go is first on PATH.
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN="+runtime.Version())
		if output, err := cmd.CombinedOutput(); err != nil {
			executable.err = fmt.Errorf("build subprocess CLI: %w\n%s", err, output)
		}
	})
	if executable.err != nil {
		t.Fatal(executable.err)
	}
	return executable.path
}
