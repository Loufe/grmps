package stagedfile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Loufe/grmps/internal/fileinput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
	"github.com/Loufe/grmps/internal/testutil/writetest"
)

func TestMediaSnapshotPreservesCheckedBytesAndReleasesFile(t *testing.T) {
	path := writetest.OriginalFile(t, "checked original")
	original, err := resource.InspectMedia(context.Background(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := SnapshotFile(context.Background(), path, original.FileDigest, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// The success path closes the snapshot explicitly to check descriptor release.
		if err := snapshot.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	}()
	if info, err := snapshot.file.Stat(); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("snapshot permissions", info, err)
	}
	if _, err := os.Stat(snapshot.file.Name()); runtime.GOOS != "windows" && !os.IsNotExist(err) {
		t.Fatal("snapshot path retained", err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		body, err := snapshot.OpenBody()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(body)
		testcheck.Check(t).Error(body.Close())
		if err != nil || string(data) != "checked original" {
			t.Fatal("source changes reached snapshot", string(data), err)
		}
	}
	if _, err := SnapshotFile(context.Background(), path, original.FileDigest, ""); err == nil {
		t.Fatal("changed manifest accepted")
	}
	if err := snapshot.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snapshot.file.Name()); !os.IsNotExist(err) {
		t.Fatal("closed snapshot path retained", err)
	}
	if _, err := snapshot.file.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Fatal("snapshot descriptor retained", err)
	}
	if _, err := snapshot.OpenBody(); !errors.Is(err, os.ErrClosed) {
		t.Fatal("closed snapshot reopened", err)
	}
}

type cancelWriter struct{ cancel context.CancelFunc }

func (w cancelWriter) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestMediaHashingStopsBetweenReadsOnCancellation(t *testing.T) {
	path := writetest.OriginalFile(t, string(bytes.Repeat([]byte("x"), 4096)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := resource.InspectMedia(ctx, path, cancelWriter{cancel}); !errors.Is(err, context.Canceled) {
		t.Fatal("hashing ignored cancellation", err)
	}
}
func TestMediaSnapshotCancellationCleansTemporaryFiles(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	path := writetest.OriginalFile(t, "original")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := SnapshotFile(ctx, path, fileinput.FileDigest{}, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := SnapshotFile(context.Background(), path, fileinput.FileDigest{Bytes: 1, SHA256: "wrong"}, ""); err == nil {
		t.Fatal("bad checksum accepted")
	}
	files, err := os.ReadDir(temp)
	if err != nil || len(files) != 0 {
		t.Fatal("temporary snapshot leaked", files, err)
	}
}

func TestMediaSnapshotUsesBoundedMemory(t *testing.T) {
	allocation := func(size int64) uint64 {
		path := filepath.Join(t.TempDir(), "large.bin")
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := file.Truncate(size); err != nil {
			t.Fatal(err)
		}
		testcheck.Check(t).Error(file.Close())
		if _, err := resource.InspectMedia(context.Background(), path, nil); err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		snapshot, err := SnapshotFile(context.Background(), path, fileinput.FileDigest{}, "")
		if err != nil {
			t.Fatal(err)
		}
		testcheck.Check(t).Error(snapshot.Close())
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	small, large := allocation(16<<10), allocation(32<<20)
	if large > small+(1<<20) {
		t.Fatalf("snapshot allocation grew with file: small=%d large=%d", small, large)
	}
	t.Logf("16 KiB snapshot allocated %d bytes; 32 MiB snapshot allocated %d bytes", small, large)
}

func TestMediaSnapshotUsesSelectedStagingAndKeepsImmutableBytes(t *testing.T) {
	root := t.TempDir()
	original := writetest.OriginalFile(t, "checked source original")
	snapshot, err := SnapshotFile(t.Context(), original, fileinput.FileDigest{}, root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(snapshot.Close()) }()
	if filepath.Dir(snapshot.file.Name()) != root {
		t.Fatal("staging directory ignored", snapshot.file.Name())
	}
	if err := os.WriteFile(original, []byte("later edit"), 0600); err != nil {
		t.Fatal(err)
	}
	body, err := snapshot.OpenBody()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { testcheck.Check(t).Error(body.Close()) }()
	data, err := io.ReadAll(body)
	if err != nil || string(data) != "checked source original" {
		t.Fatal("selected staging lost immutable original", string(data), err)
	}
}
