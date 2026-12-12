package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Loufe/grmps/internal/jsoninput"
	"github.com/Loufe/grmps/internal/resource"
	"github.com/Loufe/grmps/internal/testutil/grampsfake"
	"github.com/Loufe/grmps/internal/testutil/testcheck"
)

func TestSaveStreamsLargeBinaryDownloadWithBoundedMemory(t *testing.T) {
	// Not parallel: the process-wide allocation count measures this download.
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "synthetic-token")
	const size = 32 << 20
	block := bytes.Repeat([]byte{0, 0xff, 0x1a, '\n'}, 16<<10)
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/media/abc" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"abc","gramps_id":"O1"}`))
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", fmt.Sprint(size))
		for range size / len(block) {
			if _, err := w.Write(block); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "original.bin")
	args := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "media", "download", "handle:abc", "--output", "-", "--save", path}
	var output, diagnostic bytes.Buffer
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := Run(t.Context(), "test", args, Streams{Out: &output, Err: &diagnostic}, environment(t))
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal("binary save failed", err, diagnostic.String())
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	if allocated > size/2 {
		t.Fatalf("saving %d bytes allocated %d bytes; capture grew with the download", size, allocated)
	}
	t.Logf("saved %d binary bytes with %d Go bytes allocated", size, allocated)
	want := sha256.New()
	for range size / len(block) {
		want.Write(block)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	actual := sha256.New()
	n, copyErr := io.Copy(actual, file)
	if err := errors.Join(copyErr, file.Close()); err != nil || n != size || !bytes.Equal(actual.Sum(nil), want.Sum(nil)) {
		t.Fatal("binary bytes changed", n, err)
	}
	assertSavedReceipt(t, output.Bytes(), path, n, actual.Sum(nil))
}

func TestSavePublishesPartialOutputAfterCancellation(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "synthetic-token")
	block := bytes.Repeat([]byte("synthetic partial binary\x00"), 4096)
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/media/abc" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"abc","gramps_id":"O1"}`))
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(2*len(block)))
		testcheck.Check(t).Result(w.Write(block))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	directory := t.TempDir()
	path := filepath.Join(directory, "partial.bin")
	args := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "media", "download", "handle:abc", "--output", "-", "--save", path}
	var output, diagnostic bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	env := environment(t)
	go func() { done <- Run(ctx, "test", args, Streams{Out: &output, Err: &diagnostic}, env) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		captures, err := filepath.Glob(filepath.Join(directory, ".grmps-*"))
		if err != nil {
			t.Fatal(err)
		}
		written := false
		for _, capture := range captures {
			// Stat asks the file itself; an NTFS directory listing, which
			// ReadDir's entries come from, can lag behind a file still open
			// for writing.
			info, err := os.Stat(capture)
			if err == nil && info.Size() > 0 {
				written = true
			}
		}
		if written {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("download did not stream into its private capture")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := testcheck.Receive(t, done, "partial download to finish after cancellation"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation cause lost", err, diagnostic.String())
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || !bytes.HasPrefix(block, data) {
		t.Fatal("partial output lost or changed", len(data), err)
	}
	sum := sha256.Sum256(data)
	assertSavedReceipt(t, output.Bytes(), path, int64(len(data)), sum[:])
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Fatal("cancelled capture leaked", entries, err)
	}
}

func assertSavedReceipt(t *testing.T, output []byte, path string, size int64, digest []byte) {
	t.Helper()
	var receipt resource.Object
	if err := jsoninput.Decode(output, &receipt); err != nil || receipt.Str("saved") != path || receipt.Str("bytes") != fmt.Sprint(size) || receipt.Str("sha256") != hex.EncodeToString(digest) {
		t.Fatal("receipt differs from saved bytes", string(output), err)
	}
}

func TestSaveReplaysBinaryAfterPublicationFailure(t *testing.T) {
	t.Parallel()
	cleanEnvironment(t)
	setEnv(t, "GRAMPS_TOKEN", "synthetic-token")
	directory := t.TempDir()
	path := filepath.Join(directory, "original.bin")
	payload := bytes.Repeat([]byte{0, 0xff, '\n', 0x1a}, 2048)
	server := httptest.NewServer(grampsfake.Handler(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/media/abc" {
			testcheck.Check(t).Result(fmt.Fprint(w, `{"handle":"abc","gramps_id":"O1"}`))
			return
		}
		if err := os.WriteFile(path, []byte("earlier output"), 0600); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		testcheck.Check(t).Result(w.Write(payload))
	}))
	defer server.Close()
	args := []string{"--url", server.URL, "--config", filepath.Join(t.TempDir(), "absent.json"), "media", "download", "handle:abc", "--output", "-", "--save", path}
	var output, diagnostic bytes.Buffer
	err := Run(t.Context(), "test", args, Streams{Out: &output, Err: &diagnostic}, environment(t))
	if !errors.Is(err, os.ErrExist) || !bytes.Equal(output.Bytes(), payload) {
		t.Fatal("publication failure did not replay exact binary output", output.Len(), err, diagnostic.String())
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "earlier output" {
		t.Fatal("existing output changed", string(data), err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Fatal("replayed capture leaked", entries, err)
	}
}
