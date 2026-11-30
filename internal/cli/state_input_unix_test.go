//go:build unix

package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/fileinput"
	"golang.org/x/sys/unix"
)

func TestStateInputRejectsFIFOAndDevicesPromptly(t *testing.T) {
	t.Parallel()
	if fifo := os.Getenv("GRMPS_TEST_STATE_FIFO"); fifo != "" {
		cleanEnvironment(t)
		for _, path := range []string{fifo, "/dev/null", "/dev/zero"} {
			for _, reader := range stateInputReaders {
				if err := reader.read(t.Context(), path); !errors.Is(err, fileinput.ErrNotRegular) {
					t.Errorf("%s accepted %s: %v", reader.name, path, err)
				}
			}
			for _, args := range stateInputCommands(path, filepath.Join(t.TempDir(), "mapping.json")) {
				args = append([]string{"--deadline", "2s"}, args...)
				if _, _, err := execute(t, "", args...); !errors.Is(err, fileinput.ErrNotRegular) {
					t.Errorf("%v accepted %s: %v", args, path, err)
				}
			}
		}
		return
	}
	fifo := filepath.Join(t.TempDir(), "input.fifo")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "-test.run=^TestStateInputRejectsFIFOAndDevicesPromptly$")
	command.Env = append(os.Environ(), "GRMPS_TEST_STATE_FIFO="+fifo)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("state input blocked or failed: %v\n%s", err, output)
	}
}
