//go:build unix

package cli

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/testutil/clibinary"
	"golang.org/x/sys/unix"
)

func TestNamedFIFOInputIsRejectedBeforeBlockingOrDispatch(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "synthetic-token")
	dir := t.TempDir()
	fifo := filepath.Join(dir, "input.fifo")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	binary := clibinary.Path(t)
	for _, args := range [][]string{
		{"notes", "create", "--text", "@" + fifo, "--dry-run"},
		{"api", "POST", "notes/", "--file", fifo, "--dry-run"},
		{"auth", "import-token", "--token", "@" + fifo},
		{"import", "file", fifo, "--extension", "ged", "--target-tree", "one", "--dry-run"},
		{"collection", "inspect", fifo},
		{"media", "upload", fifo, "--dry-run"},
		{"media", "replace", "O0001", fifo, "--dry-run"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, binary, append([]string{"--url", "http://127.0.0.1:1", "--deadline", "5s"}, args...)...)
			command.Env = processEnv(t)
			output, err := command.CombinedOutput()
			if ctx.Err() != nil || err == nil || !strings.Contains(string(output), "regular file") {
				t.Fatalf("named FIFO blocked or escaped input validation: %v, %s", err, output)
			}
		})
	}
}
