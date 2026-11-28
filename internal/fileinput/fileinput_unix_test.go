//go:build unix

package fileinput

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestFIFOOpenDoesNotBlock(t *testing.T) {
	if path := os.Getenv("GRMPS_TEST_FILEINPUT_FIFO"); path != "" {
		if file, err := Open(t.Context(), path); file != nil || !errors.Is(err, ErrNotRegular) {
			t.Fatal("FIFO accepted", file, err)
		}
		// Exercise the open used after Stat directly, as if a previously
		// regular path had been replaced by a FIFO before descriptor validation.
		file, err := openFile(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { testcheck.Check(t).Error(file.Close()) }()
		info, err := file.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			t.Fatal("fixture did not open the FIFO", info, err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "input.fifo")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "-test.run=^TestFIFOOpenDoesNotBlock$")
	command.Env = append(os.Environ(), "GRMPS_TEST_FILEINPUT_FIFO="+path)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("FIFO open blocked or failed: %v\n%s", err, output)
	}
}
