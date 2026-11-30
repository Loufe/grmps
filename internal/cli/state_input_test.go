package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/collection"
	"github.com/Loufe/grmps/internal/config"
	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/importplan"
	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/write/native"
	"github.com/Loufe/grmps/internal/write/reconcile"
)

var stateInputReaders = []struct {
	name string
	read func(context.Context, string) error
}{
	{"bundle", func(ctx context.Context, path string) error { _, err := collection.LoadBundle(ctx, path); return err }},
	{"mapping", func(ctx context.Context, path string) error { _, err := importplan.LoadMapping(ctx, path); return err }},
	{"reconciliation", func(ctx context.Context, path string) error {
		_, err := reconcile.Load(ctx, path)
		return err
	}},
	{"native receipt", func(ctx context.Context, path string) error {
		_, err := native.ReadImportReceipt(ctx, path)
		return err
	}},
	{"session", func(ctx context.Context, path string) error { _, err := config.Load(ctx, path); return err }},
}

func TestStateReadersRejectOversizedFilesBeforeDecoding(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	path := filepath.Join(t.TempDir(), "oversized.json")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(file.Truncate(fileinput.MaxBufferedInputBytes+1), file.Close())
	if err != nil {
		t.Fatal(err)
	}
	for _, reader := range stateInputReaders {
		t.Run(reader.name, func(t *testing.T) {
			if err := reader.read(t.Context(), path); !errors.Is(err, fileinput.ErrTooLarge) {
				t.Fatal("oversized state reached decoding", err)
			}
		})
	}
	for _, args := range stateInputCommands(path, path+"-output") {
		args = append([]string{"--error-format", "json"}, args...)
		output, diagnostic, err := execute(t, "", args...)
		var report resource.Object
		if !errors.Is(err, fileinput.ErrTooLarge) || ExitCode(err) != ExitUsage || output != "" || jsoninput.Decode([]byte(diagnostic), &report) != nil || report.Obj("error").Str("code") != "invalid_input" {
			t.Fatalf("oversized command input lost its error category: %v, %s, %s, %v", args, output, diagnostic, err)
		}
	}
	// A session has no full record snapshots and uses a much smaller limit.
	if err := os.Truncate(path, (1<<20)+1); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(t.Context(), path); !errors.Is(err, fileinput.ErrTooLarge) {
		t.Fatal("session accepted more than 1 MiB", err)
	}
}

func TestStateReadersHonorDeadlineForRegularFiles(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "regular.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	for _, reader := range stateInputReaders {
		t.Run(reader.name, func(t *testing.T) {
			if err := reader.read(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("regular-file read ignored deadline", err)
			}
		})
	}
}

func stateInputCommands(path, output string) [][]string {
	return [][]string{
		{"import", "match", path, "--output", output},
		{"reconcile", "status", path},
		{"--config", path, "auth", "status"},
		{"receipt", "show", path},
	}
}

func TestStateCommandsHonorDeadlineForRegularFiles(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	path := filepath.Join(t.TempDir(), "regular.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range stateInputCommands(path, path+"-output") {
		t.Run(args[0], func(t *testing.T) {
			args = append([]string{"--deadline", "1ns"}, args...)
			if _, _, err := execute(t, "", args...); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal("command ignored deadline before reading a regular file", err)
			}
		})
	}
}
